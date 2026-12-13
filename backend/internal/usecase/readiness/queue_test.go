package readiness

import (
	"context"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func TestRequestReadinessCheck_QueuesAnnouncesAndStartsTheDrain(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)

	if err := h.uc.RequestReadinessCheck(context.Background(), 10, "ana"); err != nil {
		t.Fatalf("RequestReadinessCheck() error: %v", err)
	}
	h.uc.wait()

	if h.store.count("enqueue") != 1 {
		t.Fatalf("expected one enqueue, got %d", h.store.count("enqueue"))
	}
	if got := h.pub.statuses(10); len(got) == 0 || got[0] != "pending" {
		t.Fatalf("expected the first status event to be pending, got %v", got)
	}
	ev := h.pub.ofType(entity.EventReadinessStatus)[0]
	if ev.RepositoryName != "acme/web" || ev.ID == "" || ev.OccurredAt.IsZero() {
		t.Fatalf("status event should carry the repository name, an id and a time: %+v", ev)
	}
	if h.store.count("claim") == 0 {
		t.Fatal("expected the drain to run")
	}
}

func TestRequestReadinessCheck_StaysQuietWhenTheStatusDidNotChange(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{
		RepositoryID: 10, Status: entity.ReadinessCheckChecking, ClaimedAt: t0.Add(-time.Minute),
	})

	if err := h.uc.RequestReadinessCheck(context.Background(), 10, "ana"); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()

	if got := h.pub.ofType(entity.EventReadinessStatus); len(got) != 0 {
		t.Fatalf("a check already running is not announced again: %+v", got)
	}
	if got := h.store.check(10).Status; got != entity.ReadinessCheckChecking {
		t.Fatalf("a live claim must be left alone, status is %s", got)
	}
}

func TestRequestReadinessCheck_UsesFiveMinutesAsTheStaleClaim(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{
		RepositoryID: 10, Status: entity.ReadinessCheckChecking, ClaimedAt: t0.Add(-6 * time.Minute),
	})
	h.gh.protections["web"] = entity.BranchProtection{Known: true}

	if err := h.uc.RequestReadinessCheck(context.Background(), 10, ""); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()

	if got := h.pub.statuses(10); len(got) == 0 || got[0] != "pending" {
		t.Fatalf("a claim older than five minutes is re-queued and announced: %v", got)
	}
}

func TestRequestReadinessCheck_StopsOnACanceledContext(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := h.uc.RequestReadinessCheck(ctx, 10, "ana"); err == nil {
		t.Fatal("expected the cancellation to be returned")
	}
	if h.store.count("enqueue") != 0 {
		t.Fatal("nothing should be queued after cancellation")
	}
}

func TestEnsureReadinessChecks_QueuesTheMissingOnesAndAnnouncesEach(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb, repoAPI)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 11, Status: entity.ReadinessCheckDone})

	if err := h.uc.EnsureReadinessChecks(context.Background(), []uint64{10, 11}); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()

	if got := h.pub.statuses(10); len(got) == 0 || got[0] != "pending" {
		t.Fatalf("the repository without a row is announced as pending: %v", got)
	}
	if got := h.pub.statuses(11); len(got) != 0 {
		t.Fatalf("a repository with a row is not announced: %v", got)
	}
}

func TestEnsureReadinessChecks_OnAQuietWorkspaceCostsTwoQueriesAndStartsNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb, repoAPI)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckDone})
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 11, Status: entity.ReadinessCheckFailed})

	if err := h.uc.EnsureReadinessChecks(context.Background(), []uint64{10, 11}); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()

	if h.store.count("enqueueMissing") != 1 || h.store.count("listChecks") != 1 {
		t.Fatalf("expected exactly two queries: %+v", h.store.calls)
	}
	if h.store.count("claim") != 0 {
		t.Fatal("nothing is pending, so no drain should start")
	}
}

func TestEnsureReadinessChecks_KicksForAStaleCheckingClaim(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{
		RepositoryID: 10, Status: entity.ReadinessCheckChecking, ClaimedAt: t0.Add(-10 * time.Minute),
	})
	h.gh.protections["web"] = entity.BranchProtection{Known: true}

	if err := h.uc.EnsureReadinessChecks(context.Background(), []uint64{10}); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()

	if h.store.count("claim") == 0 {
		t.Fatal("a stale claim is pending work: the drain must start")
	}
}

func TestEnsureReadinessChecks_DoesNotKickForALiveClaim(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{
		RepositoryID: 10, Status: entity.ReadinessCheckChecking, ClaimedAt: t0.Add(-time.Minute),
	})
	if err := h.uc.EnsureReadinessChecks(context.Background(), []uint64{10}); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()
	if h.store.count("claim") != 0 {
		t.Fatal("another replica is running it: no drain here")
	}
}
