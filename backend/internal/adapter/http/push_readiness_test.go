package httpadapter_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"

	httpadapter "github.com/murilo/pr-follower/backend/internal/adapter/http"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/usecase/webhook"
)

// pushRepos knows one repository; everything else of the port is left nil on purpose (a push reads
// only the repository).
type pushRepos struct{ port.RepositoryRepository }

func (pushRepos) GetByGitHubRepoID(context.Context, int64) (*entity.Repository, error) {
	return &entity.Repository{ID: 10, GitHubRepoID: 900, FullName: "acme/web", DefaultBranch: "main"}, nil
}

type queuedCheck struct {
	repoID  uint64
	trigger string
}

type pushQueue struct{ calls []queuedCheck }

func (q *pushQueue) RequestReadinessCheck(_ context.Context, id uint64, trigger string) error {
	q.calls = append(q.calls, queuedCheck{id, trigger})
	return nil
}

func (q *pushQueue) EnsureReadinessChecks(context.Context, []uint64) error { return nil }

type noRefresh struct{}

func (noRefresh) RefreshCodeowners(context.Context, entity.Repository) error { return nil }

func TestPushWebhook_CreditsTheSenderWhenQueueingAReadinessCheck(t *testing.T) {
	t.Parallel()
	queue := &pushQueue{}
	handler := httpadapter.NewHandler(httpadapter.HandlerDeps{
		WebhookSecret: "s",
		PushUC:        webhook.NewPushIngestUseCase(pushRepos{}, noRefresh{}, webhook.WithReadinessRequester(queue)),
	})
	send := func(payload string) int {
		mac := hmac.New(sha256.New, []byte("s"))
		mac.Write([]byte(payload))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/github", bytes.NewBufferString(payload))
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		handler.GitHubWebhook(rec, req)
		return rec.Code
	}
	const head = `{"ref":"refs/heads/main","repository":{"id":900,"default_branch":"main"},"sender":{"login":"ana"},`
	if code := send(head + `"commits":[{"added":["AGENTS.md"]}]}`); code >= 300 {
		t.Fatalf("push: %d", code)
	}
	if len(queue.calls) != 1 || queue.calls[0] != (queuedCheck{10, "ana"}) {
		t.Fatalf("expected one check credited to the sender, got %+v", queue.calls)
	}
	if code := send(head + `"commits":[{"modified":["src/a.ts"]}]}`); code >= 300 || len(queue.calls) != 1 {
		t.Fatalf("a push that cannot change the checklist queues nothing: %d %+v", code, queue.calls)
	}
}
