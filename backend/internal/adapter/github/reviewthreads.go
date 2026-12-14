package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// reviewThreadsQuery reads a PR's first 100 review threads: where each stands and its first
// comment. Only GraphQL says whether a thread is resolved.
const reviewThreadsQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      reviewThreads(first: 100) {
        totalCount
        nodes {
          isResolved
          isOutdated
          path
          line
          resolvedBy { login }
          comments(first: 1) {
            totalCount
            nodes { author { __typename login avatarUrl } body url }
          }
        }
      }
    }
  }
}`

// ListReviewThreads reads a PR's review threads with the user's token. GitHub answers some
// failures with a 200 and an "errors" list; those are mapped like REST's statuses (ADR-0013).
func (c *UserClient) ListReviewThreads(ctx context.Context, accessToken, owner, name string, number int) (entity.ReviewThreadList, error) {
	if err := ctx.Err(); err != nil {
		return entity.ReviewThreadList{}, context.Cause(ctx)
	}
	payload, err := json.Marshal(map[string]any{
		"query":     reviewThreadsQuery,
		"variables": map[string]any{"owner": owner, "name": name, "number": number},
	})
	if err != nil {
		return entity.ReviewThreadList{}, fmt.Errorf("%w: encode the review threads query: %v", entity.ErrInvalidInput, err)
	}
	var answer reviewThreadsAnswer
	// A GraphQL query is a POST: ADR-0011 retries it only when GitHub says it was not processed.
	_, err = resilience.RetryNonIdempotent(ctx, c.cfg.Backoff, func(reqCtx context.Context) (struct{}, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, graphQLURL(c.cfg.APIBaseURL), bytes.NewReader(payload))
		if err != nil {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: build the review threads request: %v", entity.ErrInvalidInput, err))
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+accessToken)

		resp, err := c.cfg.HTTPClient.Do(req)
		if err != nil {
			return struct{}{}, noAnswer(reqCtx, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: github rejected the user token", entity.ErrGitHubTokenExpired))
		}
		if err := classifyHTTPStatus(resp); err != nil {
			return struct{}{}, err
		}
		answer = reviewThreadsAnswer{}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&answer); err != nil {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: unreadable answer: %v", entity.ErrGitHubUnavailable, err))
		}
		return struct{}{}, classifyGraphQLErrors(resp, answer.Errors)
	})
	if err != nil {
		return entity.ReviewThreadList{}, err
	}
	repo := answer.Data.Repository
	if repo == nil || repo.PullRequest == nil {
		return entity.ReviewThreadList{}, fmt.Errorf("%w: github returned no pull request", entity.ErrNotFound)
	}
	threads := repo.PullRequest.ReviewThreads
	out := entity.ReviewThreadList{Total: threads.TotalCount, Threads: make([]entity.ReviewThread, 0, len(threads.Nodes))}
	for _, n := range threads.Nodes {
		th := entity.ReviewThread{Path: n.Path, Resolved: n.IsResolved, Outdated: n.IsOutdated, CommentCount: n.Comments.TotalCount}
		if n.Line != nil {
			th.Line = *n.Line
		}
		if n.ResolvedBy != nil {
			th.ResolvedBy = n.ResolvedBy.Login
		}
		if len(n.Comments.Nodes) > 0 {
			first := n.Comments.Nodes[0]
			th.Body, th.URL = first.Body, first.URL
			if first.Author != nil { // a deleted account ("ghost") has no author
				th.AuthorLogin, th.AuthorType, th.AuthorAvatarURL = first.Author.Login, first.Author.Typename, first.Author.AvatarURL
			}
		}
		out.Threads = append(out.Threads, th)
	}
	return out, nil
}

type reviewThreadsAnswer struct {
	Data struct {
		Repository *struct {
			PullRequest *struct {
				ReviewThreads struct {
					TotalCount int `json:"totalCount"`
					Nodes      []struct {
						IsResolved bool   `json:"isResolved"`
						IsOutdated bool   `json:"isOutdated"`
						Path       string `json:"path"`
						Line       *int   `json:"line"`
						ResolvedBy *struct {
							Login string `json:"login"`
						} `json:"resolvedBy"`
						Comments struct {
							TotalCount int `json:"totalCount"`
							Nodes      []struct {
								Author *struct {
									Typename  string `json:"__typename"`
									Login     string `json:"login"`
									AvatarURL string `json:"avatarUrl"`
								} `json:"author"`
								Body string `json:"body"`
								URL  string `json:"url"`
							} `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// classifyGraphQLErrors maps the errors GraphQL reports inside a 200 to a domain kind (ADR-0013).
func classifyGraphQLErrors(resp *http.Response, errs []graphQLError) error {
	if len(errs) == 0 {
		return nil
	}
	first := errs[0]
	switch first.Type {
	case "NOT_FOUND":
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrNotFound, first.Message))
	case "FORBIDDEN":
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrForbidden, first.Message))
	case "RATE_LIMITED":
		wait := secondaryLimitWait
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			wait = time.Until(time.Unix(reset, 0)) + rateLimitMargin
		}
		limit := &entity.RateLimitedError{ResetAt: time.Now().Add(wait)}
		if wait <= maxRateLimitWait {
			return resilience.RetryAfter(limit, wait)
		}
		return resilience.Permanent(limit)
	default:
		return resilience.Permanent(fmt.Errorf("%w: graphql: %s", entity.ErrGitHubUnavailable, first.Message))
	}
}

// graphQLURL is GitHub's GraphQL endpoint for a REST base: api.github.com/graphql, or
// <host>/api/graphql on GitHub Enterprise Server, whose REST base is <host>/api/v3.
func graphQLURL(apiBase string) string {
	if base, ok := strings.CutSuffix(apiBase, "/api/v3"); ok {
		return base + "/api/graphql"
	}
	return apiBase + "/graphql"
}
