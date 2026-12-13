package webhook_test

import (
	"context"
	"errors"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/webhook"
)

type recordingRefresher struct {
	repos []string
	err   error
}

func (r *recordingRefresher) RefreshCodeowners(_ context.Context, repo entity.Repository) error {
	r.repos = append(r.repos, repo.FullName)
	return r.err
}

func pushPayload(mutate ...func(*webhook.PushEventPayload)) webhook.PushEventPayload {
	p := webhook.PushEventPayload{GitHubRepoID: 9001, Ref: "refs/heads/main", DefaultBranch: "main", ChangedPaths: []string{".github/CODEOWNERS"}}
	for _, m := range mutate {
		m(&p)
	}
	return p
}

func newPushIngest(refresher *recordingRefresher) *webhook.PushIngestUseCase {
	repos := &fakeRepoRepo{repo: &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "arvore/hive-web", DefaultBranch: "main"}}
	return webhook.NewPushIngestUseCase(repos, refresher)
}

func TestIngestPushEvent_RefreshesWhenTheDefaultBranchChangesCodeowners(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*webhook.PushEventPayload){
		".github/CODEOWNERS": func(p *webhook.PushEventPayload) {},
		"the root file":      func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"src/a.ts", "CODEOWNERS"} },
		"docs/CODEOWNERS":    func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"docs/CODEOWNERS"} },
		"a truncated push (GitHub lists at most 20 commits): cannot rule it out": func(p *webhook.PushEventPayload) {
			p.ChangedPaths, p.Truncated = []string{"src/a.ts"}, true
		},
	} {
		refresher := &recordingRefresher{}
		if err := newPushIngest(refresher).IngestPushEvent(context.Background(), pushPayload(mutate)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(refresher.repos) != 1 || refresher.repos[0] != "arvore/hive-web" {
			t.Errorf("%s: expected one refresh, got %v", name, refresher.repos)
		}
	}
}

func TestIngestPushEvent_IgnoresWhatCannotChangeTheRulesInForce(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*webhook.PushEventPayload){
		"another file":                func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"src/app.ts", "README.md"} },
		"no files at all":             func(p *webhook.PushEventPayload) { p.ChangedPaths = nil },
		"a CODEOWNERS in a subfolder": func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"src/CODEOWNERS"} },
		"a feature branch":            func(p *webhook.PushEventPayload) { p.Ref = "refs/heads/feat/x" },
		"a tag":                       func(p *webhook.PushEventPayload) { p.Ref = "refs/tags/v1" },
		"a deleted branch":            func(p *webhook.PushEventPayload) { p.Deleted = true },
		"a branch named like the default one but elsewhere": func(p *webhook.PushEventPayload) { p.Ref = "refs/heads/release/main" },
	} {
		refresher := &recordingRefresher{}
		if err := newPushIngest(refresher).IngestPushEvent(context.Background(), pushPayload(mutate)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(refresher.repos) != 0 {
			t.Errorf("%s: nothing to refresh, got %v", name, refresher.repos)
		}
	}
}

func TestIngestPushEvent_UsesTheStoredDefaultBranchWhenThePayloadHasNone(t *testing.T) {
	t.Parallel()
	refresher := &recordingRefresher{}
	err := newPushIngest(refresher).IngestPushEvent(context.Background(), pushPayload(func(p *webhook.PushEventPayload) { p.DefaultBranch = "" }))
	if err != nil || len(refresher.repos) != 1 {
		t.Fatalf("err=%v refreshes=%v", err, refresher.repos)
	}
}

func TestIngestPushEvent_UnknownRepositoryFailureAndCancellation(t *testing.T) {
	t.Parallel()
	refresher := &recordingRefresher{}
	unknown := webhook.NewPushIngestUseCase(&fakeRepoRepo{err: entity.ErrNotFound}, refresher)
	if err := unknown.IngestPushEvent(context.Background(), pushPayload()); err != nil || len(refresher.repos) != 0 {
		t.Fatalf("a repository nobody follows is ignored: err=%v refreshes=%v", err, refresher.repos)
	}

	boom := errors.New("nobody can read")
	failing := &recordingRefresher{err: boom}
	if err := newPushIngest(failing).IngestPushEvent(context.Background(), pushPayload()); !errors.Is(err, boom) {
		t.Fatalf("a refresh that failed must fail the delivery (so it shows red and can be redelivered): %v", err)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newPushIngest(&recordingRefresher{}).IngestPushEvent(canceled, pushPayload()); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

// convergingRefresher behaves like the real one: it writes only when the repository's rules differ
// from what GitHub holds now.
type convergingRefresher struct{ writes int }

func (c *convergingRefresher) RefreshCodeowners(_ context.Context, repo entity.Repository) error {
	if repo.CodeownersStatus != entity.CodeownersPresent {
		c.writes++
		return nil
	}
	return nil
}

func TestIngestPushEvent_RedeliverAfterTheRulesAreCurrentIsANoOp(t *testing.T) {
	t.Parallel()
	// GitHub redelivers (a manual redelivery, or a retry after a failed answer): the use case keeps
	// no state of its own, so every delivery just asks for a refresh and a current cache is left alone.
	current := &fakeRepoRepo{repo: &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "arvore/hive-web", DefaultBranch: "main", CodeownersStatus: entity.CodeownersPresent}}
	refresher := &convergingRefresher{}
	uc := webhook.NewPushIngestUseCase(current, refresher)
	for range 3 {
		if err := uc.IngestPushEvent(context.Background(), pushPayload()); err != nil {
			t.Fatal(err)
		}
	}
	if refresher.writes != 0 {
		t.Fatalf("a redelivered push must not change anything once the rules are current, got %d writes", refresher.writes)
	}
}

type readinessCall struct {
	repoID  uint64
	trigger string
}

type recordingReadiness struct {
	calls []readinessCall
	err   error
}

func (r *recordingReadiness) RequestReadinessCheck(_ context.Context, repositoryID uint64, triggerLogin string) error {
	r.calls = append(r.calls, readinessCall{repositoryID, triggerLogin})
	return r.err
}

func (r *recordingReadiness) EnsureReadinessChecks(context.Context, []uint64) error { return nil }

func newPushIngestWithReadiness(refresher *recordingRefresher, readiness *recordingReadiness) *webhook.PushIngestUseCase {
	repos := &fakeRepoRepo{repo: &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "arvore/hive-web", DefaultBranch: "main"}}
	return webhook.NewPushIngestUseCase(repos, refresher, webhook.WithReadinessRequester(readiness))
}

func TestIngestPushEvent_QueuesAReadinessCheckCreditingThePusher(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*webhook.PushEventPayload){
		"an agent guidelines file": func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"src/a.ts", "AGENTS.md"} },
		"a workflow":               func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{".github/workflows/ci.yml"} },
		"a package manifest":       func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"web/package.json"} },
		"a truncated push":         func(p *webhook.PushEventPayload) { p.ChangedPaths, p.Truncated = []string{"src/a.ts"}, true },
	} {
		readiness := &recordingReadiness{}
		refresher := &recordingRefresher{}
		err := newPushIngestWithReadiness(refresher, readiness).IngestPushEvent(context.Background(),
			pushPayload(mutate, func(p *webhook.PushEventPayload) { p.PusherLogin = "ana" }))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(readiness.calls) != 1 || readiness.calls[0] != (readinessCall{10, "ana"}) {
			t.Errorf("%s: expected one check queued for repository 10 by ana, got %+v", name, readiness.calls)
		}
	}
}

func TestIngestPushEvent_DoesNotQueueAReadinessCheckForWhatCannotChangeTheChecklist(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*webhook.PushEventPayload){
		"another file":     func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"src/app.ts"} },
		"a feature branch": func(p *webhook.PushEventPayload) { p.Ref = "refs/heads/feat/x"; p.ChangedPaths = []string{"AGENTS.md"} },
		"a deleted branch": func(p *webhook.PushEventPayload) { p.Deleted = true; p.ChangedPaths = []string{"AGENTS.md"} },
	} {
		readiness := &recordingReadiness{}
		if err := newPushIngestWithReadiness(&recordingRefresher{}, readiness).IngestPushEvent(context.Background(), pushPayload(mutate)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(readiness.calls) != 0 {
			t.Errorf("%s: nothing to queue, got %+v", name, readiness.calls)
		}
	}
}

func TestIngestPushEvent_CodeownersAndReadinessAreIndependent(t *testing.T) {
	t.Parallel()
	// CODEOWNERS is both: one push triggers the refresh and the check.
	readiness, refresher := &recordingReadiness{}, &recordingRefresher{}
	if err := newPushIngestWithReadiness(refresher, readiness).IngestPushEvent(context.Background(), pushPayload()); err != nil {
		t.Fatal(err)
	}
	if len(refresher.repos) != 1 || len(readiness.calls) != 1 {
		t.Fatalf("refreshes=%v checks=%+v", refresher.repos, readiness.calls)
	}
	// A push that only matters to the checklist leaves the CODEOWNERS cache alone.
	readiness, refresher = &recordingReadiness{}, &recordingRefresher{}
	only := func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{".github/dependabot.yml"} }
	if err := newPushIngestWithReadiness(refresher, readiness).IngestPushEvent(context.Background(), pushPayload(only)); err != nil {
		t.Fatal(err)
	}
	if len(refresher.repos) != 0 || len(readiness.calls) != 1 {
		t.Fatalf("refreshes=%v checks=%+v", refresher.repos, readiness.calls)
	}
}

func TestIngestPushEvent_AFailedReadinessRequestFailsTheDeliveryButStillRefreshes(t *testing.T) {
	t.Parallel()
	boom := errors.New("queue unavailable")
	readiness, refresher := &recordingReadiness{err: boom}, &recordingRefresher{}
	err := newPushIngestWithReadiness(refresher, readiness).IngestPushEvent(context.Background(), pushPayload())
	if !errors.Is(err, boom) {
		t.Fatalf("the delivery must fail so GitHub can redeliver it: %v", err)
	}
	if len(refresher.repos) != 1 {
		t.Fatalf("the CODEOWNERS refresh is not skipped because of the queue: %v", refresher.repos)
	}
}

func TestIngestPushEvent_WithoutReadinessWiredNothingIsQueued(t *testing.T) {
	t.Parallel()
	only := func(p *webhook.PushEventPayload) { p.ChangedPaths = []string{"AGENTS.md"} }
	if err := newPushIngest(&recordingRefresher{}).IngestPushEvent(context.Background(), pushPayload(only)); err != nil {
		t.Fatal(err)
	}
}

// convergingQueue behaves like the real queue: a check already pending stays pending.
type convergingQueue struct {
	pending  map[uint64]bool
	requests int
}

func (c *convergingQueue) RequestReadinessCheck(_ context.Context, repositoryID uint64, _ string) error {
	c.requests++
	c.pending[repositoryID] = true
	return nil
}

func (c *convergingQueue) EnsureReadinessChecks(context.Context, []uint64) error { return nil }

func TestIngestPushEvent_RedeliverOnlyRequeuesTheReadinessCheck(t *testing.T) {
	t.Parallel()
	queue := &convergingQueue{pending: map[uint64]bool{}}
	repos := &fakeRepoRepo{repo: &entity.Repository{ID: 10, GitHubRepoID: 9001, FullName: "arvore/hive-web", DefaultBranch: "main", CodeownersStatus: entity.CodeownersPresent}}
	refresher := &convergingRefresher{}
	uc := webhook.NewPushIngestUseCase(repos, refresher, webhook.WithReadinessRequester(queue))
	for range 3 {
		if err := uc.IngestPushEvent(context.Background(), pushPayload()); err != nil {
			t.Fatal(err)
		}
	}
	if queue.requests != 3 || refresher.writes != 0 {
		t.Fatalf("each delivery asks exactly once and changes nothing else: requests=%d writes=%d", queue.requests, refresher.writes)
	}
	if len(queue.pending) != 1 || !queue.pending[10] {
		t.Fatalf("a redelivered push converges on one pending check, got %v", queue.pending)
	}
}
