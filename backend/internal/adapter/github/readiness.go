package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

var (
	_ port.RepositoryTreeReader   = (*UserClient)(nil)
	_ port.BranchProtectionReader = (*UserClient)(nil)
)

// readinessMaxBody caps what is read from one readiness answer. A recursive tree of a large
// repository is several MB of JSON (GitHub itself truncates it at 100,000 entries, about 10 MB);
// 16 MiB leaves headroom without letting a misbehaving server fill the memory.
const readinessMaxBody = 16 << 20

// ReadTree lists a repository's blobs at ref with one recursive call. When GitHub truncates the
// listing, it lists entity.ReadinessFallbackDirs one by one instead and reports Truncated.
func (c *UserClient) ReadTree(ctx context.Context, accessToken, owner, name, ref string) (entity.RepositoryTree, error) {
	if err := ctx.Err(); err != nil {
		return entity.RepositoryTree{}, context.Cause(ctx)
	}
	var raw struct {
		SHA       string `json:"sha"`
		Truncated bool   `json:"truncated"`
		Tree      []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
	}
	target := fmt.Sprintf("/repos/%s/%s/git/trees/%s?recursive=1", owner, name, url.PathEscape(ref))
	if err := c.getReadinessJSON(ctx, accessToken, target, &raw); err != nil {
		return entity.RepositoryTree{}, err
	}
	tree := entity.RepositoryTree{SHA: raw.SHA, Truncated: raw.Truncated}
	if !raw.Truncated {
		for _, e := range raw.Tree {
			if e.Type == "blob" {
				tree.Paths = append(tree.Paths, e.Path)
			}
		}
		return tree, nil
	}
	for _, dir := range entity.ReadinessFallbackDirs {
		if err := ctx.Err(); err != nil {
			return entity.RepositoryTree{}, context.Cause(ctx)
		}
		var entries json.RawMessage
		listing := fmt.Sprintf("/repos/%s/%s/contents?ref=%s", owner, name, url.QueryEscape(ref))
		if dir != "" {
			listing = fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", owner, name, dir, url.QueryEscape(ref))
		}
		if err := c.getReadinessJSON(ctx, accessToken, listing, &entries); err != nil {
			if errors.Is(err, entity.ErrNotFound) {
				continue // the directory does not exist
			}
			return entity.RepositoryTree{}, err
		}
		var files []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		}
		if json.Unmarshal(entries, &files) != nil {
			continue // a single file object, not a directory listing
		}
		for _, f := range files {
			if f.Type == "file" {
				tree.Paths = append(tree.Paths, f.Path)
			}
		}
	}
	return tree, nil
}

// ReadBranchProtection reports whether a branch requires pull requests: classic protection, or a
// ruleset with a pull_request rule. A plain permission refusal (not a rate limit) is Known false.
func (c *UserClient) ReadBranchProtection(ctx context.Context, accessToken, owner, name, branch string) (entity.BranchProtection, error) {
	if err := ctx.Err(); err != nil {
		return entity.BranchProtection{}, context.Cause(ctx)
	}
	escaped := url.PathEscape(branch)
	var info struct {
		Protected bool `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := c.getReadinessJSON(ctx, accessToken, fmt.Sprintf("/repos/%s/%s/branches/%s", owner, name, escaped), &info); err != nil {
		if errors.Is(err, entity.ErrForbidden) {
			return entity.BranchProtection{}, nil
		}
		return entity.BranchProtection{}, err
	}
	head := info.Commit.SHA // the head the check compares with its stored one, whatever the rules say
	if info.Protected {
		return entity.BranchProtection{Protected: true, Known: true, HeadSHA: head}, nil
	}
	if err := ctx.Err(); err != nil {
		return entity.BranchProtection{}, context.Cause(ctx)
	}
	var rules []struct {
		Type string `json:"type"`
	}
	if err := c.getReadinessJSON(ctx, accessToken, fmt.Sprintf("/repos/%s/%s/rules/branches/%s", owner, name, escaped), &rules); err != nil {
		switch {
		case errors.Is(err, entity.ErrForbidden):
			return entity.BranchProtection{HeadSHA: head}, nil
		case errors.Is(err, entity.ErrNotFound):
			// The branch exists (the call above found it): no rules endpoint answer means no ruleset.
			return entity.BranchProtection{Known: true, HeadSHA: head}, nil
		}
		return entity.BranchProtection{}, err
	}
	for _, r := range rules {
		if r.Type == "pull_request" {
			return entity.BranchProtection{Protected: true, Known: true, HeadSHA: head}, nil
		}
	}
	return entity.BranchProtection{Known: true, HeadSHA: head}, nil
}

// getReadinessJSON is a retried GET with the user's token, decoding at most readinessMaxBody bytes.
func (c *UserClient) getReadinessJSON(ctx context.Context, accessToken, path string, out any) error {
	_, err := resilience.Retry(ctx, c.cfg.Backoff, func(reqCtx context.Context) (struct{}, error) {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.cfg.APIBaseURL+path, nil)
		if err != nil {
			return struct{}{}, resilience.Permanent(err)
		}
		req.Header.Set("Accept", "application/vnd.github+json")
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
		if err := json.NewDecoder(io.LimitReader(resp.Body, readinessMaxBody)).Decode(out); err != nil {
			return struct{}{}, resilience.Permanent(fmt.Errorf("%w: unreadable answer: %v", entity.ErrGitHubUnavailable, err))
		}
		return struct{}{}, nil
	})
	return err
}
