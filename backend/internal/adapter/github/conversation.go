package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// conversationQuery reads what a brief needs of a PR in one call: its description, the first 100
// conversation comments, reviews and review threads (with up to 20 comments each).
const conversationQuery = `query($owner: String!, $name: String!, $number: Int!) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      title
      body
      author { login }
      baseRefName
      headRefName
      headRefOid
      comments(first: 100) { nodes { author { __typename login } body createdAt } }
      reviews(first: 100) { nodes { author { __typename login } state body submittedAt } }
      reviewThreads(first: 100) {
        nodes {
          isResolved
          isOutdated
          path
          line
          comments(first: 20) { nodes { author { __typename login } body createdAt } }
        }
      }
    }
  }
}`

type gqlAuthor struct {
	Typename string `json:"__typename"`
	Login    string `json:"login"`
}

type gqlComment struct {
	Author    *gqlAuthor `json:"author"`
	Body      string     `json:"body"`
	CreatedAt time.Time  `json:"createdAt"`
}

type conversationAnswer struct {
	Data struct {
		Repository *struct {
			PullRequest *struct {
				Title       string     `json:"title"`
				Body        string     `json:"body"`
				Author      *gqlAuthor `json:"author"`
				BaseRefName string     `json:"baseRefName"`
				HeadRefName string     `json:"headRefName"`
				HeadRefOid  string     `json:"headRefOid"`
				Comments    struct {
					Nodes []gqlComment `json:"nodes"`
				} `json:"comments"`
				Reviews struct {
					Nodes []struct {
						Author      *gqlAuthor `json:"author"`
						State       string     `json:"state"`
						Body        string     `json:"body"`
						SubmittedAt time.Time  `json:"submittedAt"`
					} `json:"nodes"`
				} `json:"reviews"`
				ReviewThreads struct {
					Nodes []struct {
						IsResolved bool   `json:"isResolved"`
						IsOutdated bool   `json:"isOutdated"`
						Path       string `json:"path"`
						Line       *int   `json:"line"`
						Comments   struct {
							Nodes []gqlComment `json:"nodes"`
						} `json:"comments"`
					} `json:"nodes"`
				} `json:"reviewThreads"`
			} `json:"pullRequest"`
		} `json:"repository"`
	} `json:"data"`
	Errors []graphQLError `json:"errors"`
}

func (a gqlAuthor) login() string { return a.Login }

func comment(c gqlComment) entity.ConversationComment {
	out := entity.ConversationComment{Body: c.Body, CreatedAt: c.CreatedAt.UTC()}
	if c.Author != nil { // a deleted account ("ghost") has no author
		out.AuthorLogin, out.AuthorType = c.Author.login(), c.Author.Typename
	}
	return out
}

// ReadPullRequestConversation reads a PR's description and conversation with the user's token
// (docs/implementation-plan.md §8). Nothing of it is stored.
func (c *UserClient) ReadPullRequestConversation(ctx context.Context, accessToken, owner, name string, number int) (entity.PullRequestConversation, error) {
	if err := ctx.Err(); err != nil {
		return entity.PullRequestConversation{}, context.Cause(ctx)
	}
	payload, err := json.Marshal(map[string]any{
		"query":     conversationQuery,
		"variables": map[string]any{"owner": owner, "name": name, "number": number},
	})
	if err != nil {
		return entity.PullRequestConversation{}, fmt.Errorf("%w: encode the conversation query: %v", entity.ErrInvalidInput, err)
	}
	var answer conversationAnswer
	// A GraphQL query is a POST: ADR-0011 retries it only when GitHub says it was not processed.
	_, err = resilience.RetryNonIdempotent(ctx, c.cfg.Backoff, func(reqCtx context.Context) (struct{}, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, graphQLURL(c.cfg.APIBaseURL), bytes.NewReader(payload))
		if err != nil {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: build the conversation request: %v", entity.ErrInvalidInput, err))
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
		answer = conversationAnswer{}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&answer); err != nil {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: unreadable answer: %v", entity.ErrGitHubUnavailable, err))
		}
		return struct{}{}, classifyGraphQLErrors(resp, answer.Errors)
	})
	if err != nil {
		return entity.PullRequestConversation{}, err
	}
	if answer.Data.Repository == nil || answer.Data.Repository.PullRequest == nil {
		return entity.PullRequestConversation{}, fmt.Errorf("%w: github returned no pull request", entity.ErrNotFound)
	}
	pr := answer.Data.Repository.PullRequest
	out := entity.PullRequestConversation{
		Title: pr.Title, Body: pr.Body, BaseRef: pr.BaseRefName, HeadRef: pr.HeadRefName, HeadSHA: pr.HeadRefOid,
	}
	if pr.Author != nil {
		out.AuthorLogin = pr.Author.Login
	}
	for _, n := range pr.Comments.Nodes {
		out.Comments = append(out.Comments, comment(n))
	}
	for _, n := range pr.Reviews.Nodes {
		r := entity.ConversationReview{State: n.State, Body: n.Body, SubmittedAt: n.SubmittedAt.UTC()}
		if n.Author != nil {
			r.AuthorLogin, r.AuthorType = n.Author.Login, n.Author.Typename
		}
		out.Reviews = append(out.Reviews, r)
	}
	for _, n := range pr.ReviewThreads.Nodes {
		th := entity.ConversationThread{Path: n.Path, Resolved: n.IsResolved, Outdated: n.IsOutdated}
		if n.Line != nil {
			th.Line = *n.Line
		}
		for _, cm := range n.Comments.Nodes {
			th.Comments = append(th.Comments, comment(cm))
		}
		out.Threads = append(out.Threads, th)
	}
	return out, nil
}

// GetRepositoryFileAt reads a file at a branch or commit with the given token (a brief reads the
// repository's rules at the PR's base branch, so a PR cannot rewrite the rules of its own review).
func (c *UserClient) GetRepositoryFileAt(ctx context.Context, accessToken, owner, name, path, ref string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	target := fmt.Sprintf("%s/repos/%s/%s/contents/%s?ref=%s", c.cfg.APIBaseURL, owner, name,
		strings.TrimPrefix(path, "/"), url.QueryEscape(ref))
	return resilience.Retry(ctx, c.cfg.Backoff, func(reqCtx context.Context) ([]byte, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
		if err != nil {
			return nil, resilience.Permanent(fmt.Errorf("%w: build the file request: %v", entity.ErrInvalidInput, err))
		}
		req.Header.Set("Accept", "application/vnd.github.raw+json")
		req.Header.Set("Authorization", "Bearer "+accessToken)
		resp, err := c.cfg.HTTPClient.Do(req)
		if err != nil {
			return nil, noAnswer(reqCtx, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			return nil, resilience.Permanent(fmt.Errorf("%w: github rejected the user token", entity.ErrGitHubTokenExpired))
		}
		if err := classifyHTTPStatus(resp); err != nil {
			return nil, err
		}
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	})
}
