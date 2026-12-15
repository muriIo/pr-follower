package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func TestUserClient_ReadPullRequestConversation(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer ghu_a" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Variables["number"] != float64(7) || !strings.Contains(req.Query, "reviewThreads") {
			t.Errorf("request = %+v", req)
		}
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":{
			"title":"Add retries","body":"Why.","author":{"login":"ana"},"baseRefName":"main","headRefName":"feat/x","headRefOid":"abc",
			"comments":{"nodes":[{"author":{"__typename":"User","login":"bruno"},"body":"Question?","createdAt":"2026-12-14T10:00:00Z"}]},
			"reviews":{"nodes":[{"author":{"__typename":"Bot","login":"copilot"},"state":"COMMENTED","body":"Looks fine.","submittedAt":"2026-12-14T11:00:00Z"}]},
			"reviewThreads":{"nodes":[{"isResolved":false,"isOutdated":false,"path":"a.go","line":3,
				"comments":{"nodes":[{"author":null,"body":"ghost","createdAt":"2026-12-14T12:00:00Z"},{"author":{"__typename":"User","login":"ana"},"body":"done","createdAt":"2026-12-14T12:05:00Z"}]}}]}
		}}}}`))
	}))
	defer server.Close()

	got, err := newUserClient(server).ReadPullRequestConversation(context.Background(), "ghu_a", "acme", "api", 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Add retries" || got.Body != "Why." || got.AuthorLogin != "ana" || got.BaseRef != "main" || got.HeadRef != "feat/x" || got.HeadSHA != "abc" {
		t.Fatalf("metadata: %+v", got)
	}
	if len(got.Comments) != 1 || got.Comments[0].AuthorLogin != "bruno" || !got.Comments[0].CreatedAt.Equal(time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("comments: %+v", got.Comments)
	}
	if len(got.Reviews) != 1 || !got.Reviews[0].IsBotReview() || got.Reviews[0].State != "COMMENTED" {
		t.Fatalf("reviews: %+v", got.Reviews)
	}
	th := got.Threads[0]
	if th.Path != "a.go" || th.Line != 3 || len(th.Comments) != 2 || th.Comments[0].AuthorLogin != "" || th.Comments[1].Body != "done" {
		t.Fatalf("threads: %+v", got.Threads)
	}
}

func TestUserClient_ReadPullRequestConversationMapsErrors(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":null}},"errors":[{"type":"NOT_FOUND","message":"nope"}]}`))
	}))
	defer server.Close()
	if _, err := newUserClient(server).ReadPullRequestConversation(context.Background(), "t", "o", "r", 1); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestUserClient_GetRepositoryFileAtReadsTheRef(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/api/contents/.github/pull_request_template.md" || r.URL.Query().Get("ref") != "release/1.0" {
			t.Errorf("request %s ?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte("## What changed"))
	}))
	defer server.Close()
	raw, err := newUserClient(server).GetRepositoryFileAt(context.Background(), "t", "acme", "api", ".github/pull_request_template.md", "release/1.0")
	if err != nil || string(raw) != "## What changed" {
		t.Fatalf("%q %v", raw, err)
	}
}
