package github_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// routeServer answers by "path?query" (query only when non-empty) with a status and JSON body.
type route struct {
	status int
	body   string
}

func routeServer(t *testing.T, routes map[string]route) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var seen []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.EscapedPath()
		if r.URL.RawQuery != "" {
			key += "?" + r.URL.RawQuery
		}
		mu.Lock()
		seen = append(seen, key)
		mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer ghu" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		rt, ok := routes[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(rt.status)
		_, _ = w.Write([]byte(rt.body))
	}))
	t.Cleanup(server.Close)
	return server, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func TestReadTree_ReturnsOnlyBlobs(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, map[string]route{
		"/repos/acme/web/git/trees/main?recursive=1": {200, `{"sha":"abc","truncated":false,"tree":[
			{"path":".github","type":"tree"},{"path":".github/CODEOWNERS","type":"blob"},
			{"path":"vendor/x","type":"commit"},{"path":"go.mod","type":"blob"}]}`},
	})
	got, err := newUserClient(server).ReadTree(context.Background(), "ghu", "acme", "web", "main")
	if err != nil {
		t.Fatal(err)
	}
	want := entity.RepositoryTree{SHA: "abc", Paths: []string{".github/CODEOWNERS", "go.mod"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
}

func TestReadTree_EscapesTheRef(t *testing.T) {
	t.Parallel()
	server, seen := routeServer(t, map[string]route{
		"/repos/acme/web/git/trees/feat%2Fx?recursive=1": {200, `{"sha":"s","tree":[]}`},
	})
	if _, err := newUserClient(server).ReadTree(context.Background(), "ghu", "acme", "web", "feat/x"); err != nil {
		t.Fatalf("%v (saw %v)", err, seen())
	}
}

func TestReadTree_TruncatedFallsBackToTheKnownDirectories(t *testing.T) {
	t.Parallel()
	server, seen := routeServer(t, map[string]route{
		"/repos/acme/web/git/trees/main?recursive=1":          {200, `{"sha":"abc","truncated":true,"tree":[{"path":"ignored","type":"blob"}]}`},
		"/repos/acme/web/contents?ref=main":                   {200, `[{"path":"go.mod","type":"file"},{"path":".github","type":"dir"}]`},
		"/repos/acme/web/contents/.github?ref=main":           {200, `[{"path":".github/CODEOWNERS","type":"file"},{"path":".github/workflows","type":"dir"}]`},
		"/repos/acme/web/contents/.github/workflows?ref=main": {200, `[{"path":".github/workflows/ci.yml","type":"file"}]`},
		// .github/PULL_REQUEST_TEMPLATE is absent: 404 means the directory does not exist.
	})
	got, err := newUserClient(server).ReadTree(context.Background(), "ghu", "acme", "web", "main")
	if err != nil {
		t.Fatalf("%v (saw %v)", err, seen())
	}
	want := entity.RepositoryTree{SHA: "abc", Truncated: true,
		Paths: []string{"go.mod", ".github/CODEOWNERS", ".github/workflows/ci.yml"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if n := len(seen()); n != 1+len(entity.ReadinessFallbackDirs) {
		t.Fatalf("expected the tree plus one listing per fallback dir, saw %v", seen())
	}
}

func TestReadTree_UnknownRepositoryIsNotFound(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, nil)
	_, err := newUserClient(server).ReadTree(context.Background(), "ghu", "acme", "web", "main")
	if !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestReadTree_ARejectedTokenIsExpired(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, nil)
	_, err := newUserClient(server).ReadTree(context.Background(), "bad", "acme", "web", "main")
	if !errors.Is(err, entity.ErrGitHubTokenExpired) {
		t.Fatalf("got %v", err)
	}
}

func TestReadTree_RetriesAServerError(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"sha":"abc","tree":[{"path":"a","type":"blob"}]}`))
	}))
	defer server.Close()
	got, err := newUserClient(server).ReadTree(context.Background(), "ghu", "acme", "web", "main")
	if err != nil || len(got.Paths) != 1 || hits.Load() != 2 {
		t.Fatalf("got %+v err %v hits %d", got, err, hits.Load())
	}
}

func TestReadTree_CancelledContext(t *testing.T) {
	t.Parallel()
	server, seen := routeServer(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newUserClient(server).ReadTree(ctx, "ghu", "acme", "web", "main"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if len(seen()) != 0 {
		t.Fatalf("no request expected: %v", seen())
	}
}

func TestReadBranchProtection(t *testing.T) {
	t.Parallel()
	const branch = "/repos/acme/web/branches/main"
	const rules = "/repos/acme/web/rules/branches/main"
	cases := map[string]struct {
		routes map[string]route
		want   entity.BranchProtection
	}{
		"classic protection": {
			map[string]route{branch: {200, `{"protected":true,"commit":{"sha":"c1"}}`}},
			entity.BranchProtection{Protected: true, Known: true, HeadSHA: "c1"},
		},
		"ruleset requiring a pull request": {
			map[string]route{branch: {200, `{"protected":false,"commit":{"sha":"c2"}}`}, rules: {200, `[{"type":"deletion"},{"type":"pull_request"}]`}},
			entity.BranchProtection{Protected: true, Known: true, HeadSHA: "c2"},
		},
		"neither": {
			map[string]route{branch: {200, `{"protected":false,"commit":{"sha":"c3"}}`}, rules: {200, `[{"type":"deletion"}]`}},
			entity.BranchProtection{Known: true, HeadSHA: "c3"},
		},
		"no ruleset endpoint answer": {
			map[string]route{branch: {200, `{"protected":false,"commit":{"sha":"c4"}}`}},
			entity.BranchProtection{Known: true, HeadSHA: "c4"},
		},
		"branch call refused": {
			map[string]route{branch: {403, `{"message":"Resource not accessible by integration"}`}},
			entity.BranchProtection{},
		},
		"rules call refused": {
			map[string]route{branch: {200, `{"protected":false,"commit":{"sha":"c5"}}`}, rules: {403, `{"message":"Resource not accessible"}`}},
			entity.BranchProtection{HeadSHA: "c5"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server, _ := routeServer(t, tc.routes)
			got, err := newUserClient(server).ReadBranchProtection(context.Background(), "ghu", "acme", "web", "main")
			if err != nil || got != tc.want {
				t.Fatalf("got %+v err %v, want %+v", got, err, tc.want)
			}
		})
	}
}

func TestReadBranchProtection_RateLimitIsAnError(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, map[string]route{
		"/repos/acme/web/branches/main": {403, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`},
	})
	got, err := newUserClient(server).ReadBranchProtection(context.Background(), "ghu", "acme", "web", "main")
	if !errors.Is(err, entity.ErrRateLimited) || got.Known {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestReadBranchProtection_UnknownBranchIsNotFound(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, nil)
	_, err := newUserClient(server).ReadBranchProtection(context.Background(), "ghu", "acme", "web", "main")
	if !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestReadBranchProtection_ARejectedTokenIsExpired(t *testing.T) {
	t.Parallel()
	server, _ := routeServer(t, nil)
	_, err := newUserClient(server).ReadBranchProtection(context.Background(), "bad", "acme", "web", "main")
	if !errors.Is(err, entity.ErrGitHubTokenExpired) {
		t.Fatalf("got %v", err)
	}
}

func TestReadBranchProtection_CancelledContext(t *testing.T) {
	t.Parallel()
	server, seen := routeServer(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := newUserClient(server).ReadBranchProtection(ctx, "ghu", "acme", "web", "main"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	if len(seen()) != 0 {
		t.Fatal(fmt.Sprint("no request expected: ", seen()))
	}
}
