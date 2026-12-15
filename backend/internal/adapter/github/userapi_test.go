package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/github"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

func newUserClient(server *httptest.Server) *github.UserClient {
	return github.NewUserClient(github.UserClientConfig{
		APIBaseURL: server.URL,
		HTTPClient: server.Client(),
		Backoff:    resilience.BackoffConfig{MaxAttempts: 2, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond},
	})
}

func TestUserClient_ListInstallations(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/installations" || r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 2,
			"installations": []map[string]any{
				{"id": 1, "account": map[string]any{"login": "octocat", "type": "User", "avatar_url": "https://a/1"},
					"repository_selection": "all", "html_url": "https://github.com/settings/installations/1"},
				{"id": 2, "account": map[string]any{"login": "acme", "type": "Organization", "avatar_url": "https://a/2"},
					"repository_selection": "selected", "html_url": "https://github.com/organizations/acme/settings/installations/2"},
			},
		})
	}))
	defer server.Close()

	got, err := newUserClient(server).ListInstallations(context.Background(), "ghu_a")
	if err != nil {
		t.Fatalf("ListInstallations() error: %v", err)
	}
	want := []entity.Installation{
		{ID: 1, AccountLogin: "octocat", AccountType: "User", AccountAvatarURL: "https://a/1", RepositorySelection: "all",
			SettingsURL: "https://github.com/settings/installations/1"},
		{ID: 2, AccountLogin: "acme", AccountType: "Organization", AccountAvatarURL: "https://a/2", RepositorySelection: "selected",
			SettingsURL: "https://github.com/organizations/acme/settings/installations/2"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestUserClient_ListInstallationRepositoriesPaginates(t *testing.T) {
	t.Parallel()
	const total = 150
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/installations/9/repositories" {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if perPage != 100 {
			t.Errorf("expected per_page=100, got %d", perPage)
		}
		var repos []map[string]any
		for i := (page-1)*perPage + 1; i <= min(page*perPage, total); i++ {
			repos = append(repos, map[string]any{
				"id": i, "name": fmt.Sprintf("r%d", i), "full_name": fmt.Sprintf("acme/r%d", i),
				"owner": map[string]any{"login": "acme"}, "private": i%2 == 0, "default_branch": "main",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "repositories": repos})
	}))
	defer server.Close()

	got, err := newUserClient(server).ListInstallationRepositories(context.Background(), "ghu_a", 9)
	if err != nil {
		t.Fatalf("ListInstallationRepositories() error: %v", err)
	}
	if len(got) != total {
		t.Fatalf("expected %d repositories across pages, got %d", total, len(got))
	}
	first := got[0]
	if first.GitHubRepoID != 1 || first.InstallationID != 9 || first.Owner != "acme" || first.Name != "r1" ||
		first.FullName != "acme/r1" || first.DefaultBranch != "main" || first.Private {
		t.Fatalf("unexpected mapping: %+v", first)
	}
	if !got[1].Private {
		t.Fatal("expected private flag to be mapped")
	}
}

func TestUserClient_MapsAuthAndNotFoundErrors(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer revoked" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	c := newUserClient(server)

	if _, err := c.ListInstallations(context.Background(), "revoked"); !errors.Is(err, entity.ErrUnauthorized) || !errors.Is(err, entity.ErrGitHubTokenExpired) {
		t.Errorf("revoked token: expected the user's GitHub access reported as gone, got %v", err)
	}
	if _, err := c.ListInstallationRepositories(context.Background(), "ghu_a", 404); !errors.Is(err, entity.ErrNotFound) {
		t.Errorf("unknown installation: expected ErrNotFound, got %v", err)
	}
}

func TestUserClient_HonorsCanceledContext(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 0})
	}))
	defer server.Close()
	c := newUserClient(server)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.ListInstallations(ctx, "t"); !errors.Is(err, context.Canceled) {
		t.Errorf("ListInstallations: expected context.Canceled, got %v", err)
	}
	if _, err := c.ListInstallationRepositories(ctx, "t", 1); !errors.Is(err, context.Canceled) {
		t.Errorf("ListInstallationRepositories: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_GetRepositoryFile(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/repos/acme/web/contents/.github/CODEOWNERS" {
			if r.Header.Get("Accept") != "application/vnd.github.raw+json" {
				t.Errorf("expected the raw media type, got %q", r.Header.Get("Accept"))
			}
			_, _ = w.Write([]byte("* @acme/web\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	c := newUserClient(server)
	ctx := context.Background()

	got, err := c.GetRepositoryFile(ctx, "ghu_a", "acme", "web", ".github/CODEOWNERS")
	if err != nil || string(got) != "* @acme/web\n" {
		t.Fatalf("GetRepositoryFile() = %q, %v", got, err)
	}
	if _, err := c.GetRepositoryFile(ctx, "ghu_a", "acme", "web", "CODEOWNERS"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("missing file: expected ErrNotFound, got %v", err)
	}
	if _, err := c.GetRepositoryFile(ctx, "revoked", "acme", "web", "CODEOWNERS"); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.GetRepositoryFile(canceled, "ghu_a", "acme", "web", "CODEOWNERS"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_ListPullRequestFilesPaginates(t *testing.T) {
	t.Parallel()
	const total = 130
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repos/acme/web/pulls/7/files" {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var files []map[string]any
		for i := (page-1)*100 + 1; i <= min(page*100, total); i++ {
			file := map[string]any{"filename": fmt.Sprintf("src/f%d.ts", i), "status": "modified", "additions": i, "deletions": 1}
			if i == 1 {
				file["patch"] = "@@ -1 +1 @@\n-old\n+new"
				file["status"] = "added"
			}
			files = append(files, file)
		}
		_ = json.NewEncoder(w).Encode(files)
	}))
	defer server.Close()
	c := newUserClient(server)

	files, err := c.ListPullRequestFiles(context.Background(), "ghu_a", "acme", "web", 7)
	if err != nil {
		t.Fatalf("ListPullRequestFiles() error: %v", err)
	}
	if len(files) != total {
		t.Fatalf("expected %d files across pages, got %d", total, len(files))
	}
	first := files[0]
	if first.Path != "src/f1.ts" || first.Status != "added" || first.Additions != 1 || first.Deletions != 1 || first.Patch == "" {
		t.Fatalf("unexpected mapping: %+v", first)
	}
	if files[1].Patch != "" {
		t.Fatal("GitHub omits patches for large or binary files; none must be invented")
	}

	if _, err := c.ListPullRequestFiles(context.Background(), "ghu_a", "acme", "web", 404); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown PR: expected ErrNotFound, got %v", err)
	}
	if _, err := c.ListPullRequestFiles(context.Background(), "revoked", "acme", "web", 7); !errors.Is(err, entity.ErrGitHubTokenExpired) {
		t.Fatalf("revoked token: expected the user's GitHub access reported as gone, got %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ListPullRequestFiles(canceled, "ghu_a", "acme", "web", 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_ListOpenPullRequestsPaginatesAndMaps(t *testing.T) {
	t.Parallel()
	const total = 130
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repos/acme/web/pulls" || r.URL.Query().Get("state") != "open" {
			http.NotFound(w, r)
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var prs []map[string]any
		for i := (page-1)*100 + 1; i <= min(page*100, total); i++ {
			prs = append(prs, map[string]any{
				"id": 5000 + i, "number": i, "title": fmt.Sprintf("PR %d", i), "html_url": fmt.Sprintf("https://github.com/acme/web/pull/%d", i),
				"draft": i == 2, "user": map[string]any{"login": "bia"},
				"head": map[string]any{"sha": fmt.Sprintf("sha%d", i)}, "base": map[string]any{"ref": "main"},
			})
		}
		_ = json.NewEncoder(w).Encode(prs)
	}))
	defer server.Close()
	c := newUserClient(server)

	prs, err := c.ListOpenPullRequests(context.Background(), "ghu_a", "acme", "web")
	if err != nil {
		t.Fatalf("ListOpenPullRequests() error: %v", err)
	}
	if len(prs) != total {
		t.Fatalf("expected %d PRs across pages, got %d", total, len(prs))
	}
	first := prs[0]
	if first.GitHubPRID != 5001 || first.Number != 1 || first.Title != "PR 1" || first.AuthorLogin != "bia" ||
		first.HeadSHA != "sha1" || first.BaseRef != "main" || first.HTMLURL != "https://github.com/acme/web/pull/1" || first.IsDraft {
		t.Fatalf("unexpected mapping: %+v", first)
	}
	if !prs[1].IsDraft {
		t.Fatal("a draft PR must be reported as draft")
	}

	if _, err := c.ListOpenPullRequests(context.Background(), "ghu_a", "acme", "missing"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown repository: expected ErrNotFound, got %v", err)
	}
	if _, err := c.ListOpenPullRequests(context.Background(), "revoked", "acme", "web"); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ListOpenPullRequests(canceled, "ghu_a", "acme", "web"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_ListCommitCheckRuns(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repos/acme/web/commits/abc123/check-runs" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 2,
			"check_runs": []map[string]any{
				{"id": 11, "name": "build", "status": "completed", "conclusion": "success", "head_sha": "abc123", "details_url": "https://ci.example.com/11", "output": map[string]any{"title": "Sem mudanças em apps/web"}},
				{"id": 12, "name": "test", "status": "in_progress", "conclusion": nil, "head_sha": "abc123"},
			},
		})
	}))
	defer server.Close()
	c := newUserClient(server)

	runs, err := c.ListCommitCheckRuns(context.Background(), "ghu_a", "acme", "web", "abc123")
	if err != nil {
		t.Fatalf("ListCommitCheckRuns() error: %v", err)
	}
	if len(runs) != 2 || runs[0] != (entity.CheckRun{ID: 11, HeadSHA: "abc123", Name: "build", Status: "completed", Conclusion: "success", Title: "Sem mudanças em apps/web", DetailsURL: "https://ci.example.com/11"}) ||
		runs[1].Status != "in_progress" || runs[1].Conclusion != "" {
		t.Fatalf("unexpected check runs: %+v", runs)
	}

	if _, err := c.ListCommitCheckRuns(context.Background(), "ghu_a", "acme", "web", "nope"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown commit: expected ErrNotFound, got %v", err)
	}
	if _, err := c.ListCommitCheckRuns(context.Background(), "revoked", "acme", "web", "abc123"); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
}

func TestUserClient_ListPullRequestReviews(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repos/acme/web/pulls/7/reviews" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": 1, "user": map[string]any{"login": "bob", "type": "User"}, "state": "APPROVED", "commit_id": "sha7", "submitted_at": "2026-11-10T09:00:00Z"},
			{"id": 2, "user": map[string]any{"login": "carol", "type": "Bot"}, "state": "CHANGES_REQUESTED", "commit_id": "sha7", "submitted_at": "2026-11-10T09:05:00Z"},
			{"id": 3, "user": map[string]any{"login": "dave"}, "state": "PENDING", "commit_id": "sha7"},
			{"id": 4, "user": nil, "state": "COMMENTED", "commit_id": "sha7", "submitted_at": "2026-11-10T09:06:00Z"},
		})
	}))
	defer server.Close()
	c := newUserClient(server)

	reviews, err := c.ListPullRequestReviews(context.Background(), "ghu_a", "acme", "web", 7)
	if err != nil {
		t.Fatalf("ListPullRequestReviews() error: %v", err)
	}
	if len(reviews) != 3 {
		t.Fatalf("a draft (PENDING) review is nobody's decision and must be skipped: %+v", reviews)
	}
	first := reviews[0]
	if first.GitHubReviewID != 1 || first.ReviewerLogin != "bob" || first.State != entity.ReviewApproved || first.CommitSHA != "sha7" ||
		!first.SubmittedAt.Equal(time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("unexpected mapping: %+v", first)
	}
	if first.ReviewerType != "User" || reviews[1].ReviewerType != "Bot" || reviews[2].ReviewerType != "" {
		t.Fatalf("reviewer types not read: %+v", reviews)
	}
	if reviews[1].State != entity.ReviewChangesRequested || reviews[2].ReviewerLogin != "" {
		t.Fatalf("unexpected mapping: %+v", reviews)
	}

	if _, err := c.ListPullRequestReviews(context.Background(), "ghu_a", "acme", "web", 8); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown PR: expected ErrNotFound, got %v", err)
	}
	if _, err := c.ListPullRequestReviews(context.Background(), "revoked", "acme", "web", 7); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ListPullRequestReviews(canceled, "ghu_a", "acme", "web", 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_GetPullRequest(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/repos/acme/web/pulls/7":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 7, "state": "open", "merged": false, "mergeable_state": "blocked", "user": map[string]any{"login": "bia"}, "head": map[string]any{"sha": "sha7"}})
		case "/repos/acme/web/pulls/8":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 8, "state": "closed", "merged": true, "user": map[string]any{"login": "bia"}, "head": map[string]any{"sha": "sha8"}})
		case "/repos/acme/web/pulls/9":
			_ = json.NewEncoder(w).Encode(map[string]any{"number": 9, "state": "closed", "merged": false, "user": nil, "head": map[string]any{"sha": "sha9"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := newUserClient(server)
	ctx := context.Background()

	open, err := c.GetPullRequest(ctx, "ghu_a", "acme", "web", 7)
	if err != nil || open != (entity.RemotePullRequestState{Open: true, HeadSHA: "sha7", AuthorLogin: "bia", MergeableState: entity.MergeableStateBlocked}) {
		t.Fatalf("open PR = %+v, %v", open, err)
	}
	merged, _ := c.GetPullRequest(ctx, "ghu_a", "acme", "web", 8)
	if merged.Open || !merged.Merged || merged.HeadSHA != "sha8" {
		t.Fatalf("merged PR = %+v", merged)
	}
	closed, _ := c.GetPullRequest(ctx, "ghu_a", "acme", "web", 9)
	if closed.Open || closed.Merged || closed.AuthorLogin != "" || closed.MergeableState != entity.MergeableStateUnknown {
		t.Fatalf("closed PR = %+v", closed)
	}
	if _, err := c.GetPullRequest(ctx, "ghu_a", "acme", "web", 10); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown PR: expected ErrNotFound, got %v", err)
	}
	if _, err := c.GetPullRequest(ctx, "revoked", "acme", "web", 7); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.GetPullRequest(canceled, "ghu_a", "acme", "web", 7); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_ListCommitStatuses(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ghu_a" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/repos/acme/web/commits/abc123/status" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"state": "pending", "total_count": 2,
			"statuses": []map[string]any{
				{"id": 31, "context": "Vercel", "state": "pending", "description": "Vercel is deploying your app", "target_url": "https://vercel.com/d/1"},
				{"id": 32, "context": "jenkins/pr-validate", "state": "success", "description": nil, "target_url": nil},
			},
		})
	}))
	defer server.Close()
	c := newUserClient(server)

	got, err := c.ListCommitStatuses(context.Background(), "ghu_a", "acme", "web", "abc123")
	if err != nil {
		t.Fatalf("ListCommitStatuses() error: %v", err)
	}
	if len(got) != 2 || got[0] != (entity.CommitStatus{ID: 31, Context: "Vercel", State: "pending", Description: "Vercel is deploying your app", TargetURL: "https://vercel.com/d/1"}) ||
		got[1] != (entity.CommitStatus{ID: 32, Context: "jenkins/pr-validate", State: "success"}) {
		t.Fatalf("unexpected statuses: %+v", got)
	}

	if _, err := c.ListCommitStatuses(context.Background(), "ghu_a", "acme", "web", "nope"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("unknown commit: expected ErrNotFound, got %v", err)
	}
	if _, err := c.ListCommitStatuses(context.Background(), "revoked", "acme", "web", "abc123"); !errors.Is(err, entity.ErrUnauthorized) {
		t.Fatalf("revoked token: expected ErrUnauthorized, got %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ListCommitStatuses(canceled, "ghu_a", "acme", "web", "abc123"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: expected context.Canceled, got %v", err)
	}
}

func TestUserClient_ListReviewThreads(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer ghu_a" {
			t.Errorf("unexpected request %s %s (auth %q)", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Variables["owner"] != "acme" || req.Variables["name"] != "api" || req.Variables["number"] != float64(7) {
			t.Errorf("variables = %v", req.Variables)
		}
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":130,"nodes":[
			{"isResolved":true,"isOutdated":false,"path":"api/a.go","line":12,"resolvedBy":{"login":"ana"},
			 "comments":{"totalCount":3,"nodes":[{"author":{"__typename":"Bot","login":"coderabbitai","avatarUrl":"https://avatars.test/cr"},"body":"Fix it.","url":"https://github.test/c/1"}]}},
			{"isResolved":false,"isOutdated":true,"path":"web/b.ts","line":null,"resolvedBy":null,
			 "comments":{"totalCount":1,"nodes":[{"author":null,"body":"ghost","url":"https://github.test/c/2"}]}}
		]}}}}}`))
	}))
	defer server.Close()

	got, err := newUserClient(server).ListReviewThreads(context.Background(), "ghu_a", "acme", "api", 7)
	if err != nil {
		t.Fatalf("ListReviewThreads: %v", err)
	}
	want := entity.ReviewThreadList{Total: 130, Threads: []entity.ReviewThread{
		{AuthorLogin: "coderabbitai", AuthorType: "Bot", AuthorAvatarURL: "https://avatars.test/cr", Body: "Fix it.", URL: "https://github.test/c/1",
			Path: "api/a.go", Line: 12, Resolved: true, ResolvedBy: "ana", CommentCount: 3},
		{Body: "ghost", URL: "https://github.test/c/2", Path: "web/b.ts", Outdated: true, CommentCount: 1},
	}}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("threads =\n%+v\nwant\n%+v", got, want)
	}
}

func TestUserClient_ListReviewThreadsOnEnterpriseServer(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/graphql" {
			t.Errorf("path = %s, want GitHub Enterprise Server's /api/graphql", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"totalCount":0,"nodes":[]}}}}}`))
	}))
	defer server.Close()
	c := github.NewUserClient(github.UserClientConfig{APIBaseURL: server.URL + "/api/v3", HTTPClient: server.Client()})
	if _, err := c.ListReviewThreads(context.Background(), "t", "o", "r", 1); err != nil {
		t.Fatalf("ListReviewThreads: %v", err)
	}
}

func TestUserClient_ListReviewThreadsMapsGraphQLErrors(t *testing.T) {
	t.Parallel()
	reset := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	cases := []struct {
		name   string
		status int
		header map[string]string
		body   string
		want   error
	}{
		{"an unknown PR", http.StatusOK, nil,
			`{"data":{"repository":{"pullRequest":null}},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a PullRequest"}]}`, entity.ErrNotFound},
		{"a repository the token cannot see", http.StatusOK, nil,
			`{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"Could not resolve to a Repository"}]}`, entity.ErrNotFound},
		{"refused", http.StatusOK, nil, `{"errors":[{"type":"FORBIDDEN","message":"Resource not accessible by integration"}]}`, entity.ErrForbidden},
		{"rate limited in the body", http.StatusOK, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": reset},
			`{"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`, entity.ErrRateLimited},
		{"rate limited by status", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": reset},
			`{"message":"API rate limit exceeded"}`, entity.ErrRateLimited},
		{"an expired token", http.StatusUnauthorized, nil, `{"message":"Bad credentials"}`, entity.ErrGitHubTokenExpired},
		{"another GraphQL error", http.StatusOK, nil, `{"errors":[{"message":"Something went wrong"}]}`, entity.ErrGitHubUnavailable},
		{"GitHub down", http.StatusBadGateway, nil, `oops`, entity.ErrGitHubUnavailable},
		{"an unreadable answer", http.StatusOK, nil, `<html>`, entity.ErrGitHubUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			_, err := newUserClient(server).ListReviewThreads(context.Background(), "t", "o", "r", 1)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestUserClient_ListReviewThreadsHonorsCanceledContext(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("no request expected once the caller gave up")
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newUserClient(server).ListReviewThreads(ctx, "t", "o", "r", 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}
