package briefmodel_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
)

func TestClient_AnswersWithTheRedirectInsteadOfFollowingIt(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Errorf("followed to %s", r.URL.Path)
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	for _, base := range []*http.Client{nil, server.Client()} {
		resp, err := briefmodel.Client(base).Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusTemporaryRedirect {
			t.Fatalf("status = %d", resp.StatusCode)
		}
	}
}

func TestClient_KeepsTheRestAndLeavesTheOriginalAlone(t *testing.T) {
	t.Parallel()
	base := &http.Client{Timeout: time.Second}
	if got := briefmodel.Client(base); got.Timeout != time.Second || base.CheckRedirect != nil {
		t.Fatalf("copy timeout %v, original changed: %v", got.Timeout, base.CheckRedirect != nil)
	}
}
