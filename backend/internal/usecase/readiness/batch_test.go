package readiness

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func manyRepos(n int) []entity.Repository {
	repos := make([]entity.Repository, 0, n)
	for i := range n {
		id := uint64(10 + i)
		name := "r" + string(rune('a'+i))
		if i == 0 {
			name = "web"
		}
		repos = append(repos, entity.Repository{ID: id, Owner: "acme", Name: name, FullName: "acme/" + name, InstallationID: 555, DefaultBranch: "main"})
	}
	return repos
}

// prepare gives every repository a readable tree and a pending check, without starting the drain,
// so a test can finish arranging the fakes before anything runs.
func prepare(h *harness, repos []entity.Repository) {
	for _, r := range repos {
		h.gh.trees[r.Name] = fullTree("t")
		h.gh.protections[r.Name] = entity.BranchProtection{Known: true, HeadSHA: "h"}
		h.store.seedCheck(entity.ReadinessCheck{RepositoryID: r.ID, Status: entity.ReadinessCheckPending})
	}
}

// start kicks the drain the way a workspace load does and waits for it to end.
func start(t *testing.T, h *harness, repos []entity.Repository) {
	t.Helper()
	ids := make([]uint64, 0, len(repos))
	for _, r := range repos {
		ids = append(ids, r.ID)
	}
	if err := h.uc.EnsureReadinessChecks(context.Background(), ids); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()
}

func TestDrain_WorksThroughTheQueueInBatchesOfTen(t *testing.T) {
	t.Parallel()
	repos := manyRepos(25)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	start(t, h, repos)

	for _, r := range repos {
		if got := h.store.check(r.ID).Status; got != entity.ReadinessCheckDone {
			t.Fatalf("%s should be done, is %s", r.Name, got)
		}
	}
	// 25 repositories: batches of 10, 10, 5, then an empty claim ends the loop.
	if got := h.store.count("claim"); got != 4 {
		t.Fatalf("expected 4 claims, got %d", got)
	}
}

func TestDrain_RunsTwoChecksAtATime(t *testing.T) {
	t.Parallel()
	repos := manyRepos(6)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	var running, peak atomic.Int32
	h.gh.onProtect = func(string) {
		n := running.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
	}
	start(t, h, repos)

	if got := peak.Load(); got != 2 {
		t.Fatalf("expected exactly two checks at once, peak was %d", got)
	}
}

func TestDrain_OneLoopPerReplica(t *testing.T) {
	t.Parallel()
	// More than one batch, so a second loop would claim the rest and run two more checks.
	repos := manyRepos(20)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	release := make(chan struct{})
	var inFlight atomic.Int32
	var peak atomic.Int32
	h.gh.onProtect = func(string) {
		n := inFlight.Add(1)
		if n > peak.Load() {
			peak.Store(n)
		}
		<-release
		inFlight.Add(-1)
	}
	h.uc.kick()
	// Kicks while a loop is running must not start a second one.
	for range 5 {
		h.uc.kick()
	}
	time.Sleep(30 * time.Millisecond)
	close(release)
	h.uc.wait()

	if got := peak.Load(); got > 2 {
		t.Fatalf("a second loop would exceed two concurrent checks, peak %d", got)
	}
}

func TestDrain_ARateLimitHandsBackTheCheckAndTheUnstartedClaimsAndSchedulesTheReset(t *testing.T) {
	t.Parallel()
	repos := manyRepos(4)
	h := newHarnessWith([]Option{withConcurrency(1)}, repos...)
	prepare(h, repos)
	reset := t0.Add(90 * time.Second)
	h.gh.protErr["web"] = &entity.RateLimitedError{ResetAt: reset}

	h.uc.kick()
	h.uc.wait()

	for _, r := range repos {
		c := h.store.check(r.ID)
		if c.Status != entity.ReadinessCheckPending || c.ErrorCode != "" {
			t.Fatalf("%s: the rate-limited check and the unstarted ones go back to pending, got %+v", r.Name, c)
		}
	}
	if got := h.store.count("claim"); got != 1 {
		t.Fatalf("a rate limit stops the loop after one claim, got %d", got)
	}
	if got := h.timer.scheduled(); len(got) != 1 || got[0] != 90*time.Second {
		t.Fatalf("expected one kick at the reset time, got %v", got)
	}
	if got := h.pub.statuses(11); got[len(got)-1] != "pending" {
		t.Fatalf("handing back is announced as pending: %v", got)
	}
	trees, _ := h.gh.reads()
	if len(trees) != 0 {
		t.Fatalf("the unstarted claims are never read: %v", trees)
	}
}

func TestDrain_TheKickAtTheResetTimeResumesTheQueue(t *testing.T) {
	t.Parallel()
	repos := manyRepos(2)
	h := newHarnessWith([]Option{withConcurrency(1)}, repos...)
	prepare(h, repos)
	h.gh.protErr["web"] = &entity.RateLimitedError{ResetAt: t0.Add(time.Minute)}
	start(t, h, repos)
	if h.store.check(10).Status != entity.ReadinessCheckPending {
		t.Fatalf("precondition: limited check is pending, got %+v", h.store.check(10))
	}

	delete(h.gh.protErr, "web") // the limit reset
	h.timer.fire()
	h.uc.wait()

	for _, r := range repos {
		if got := h.store.check(r.ID).Status; got != entity.ReadinessCheckDone {
			t.Fatalf("%s should be done after the reset, is %s", r.Name, got)
		}
	}
}

func TestDrain_TwoRateLimitedChecksScheduleOneKick(t *testing.T) {
	t.Parallel()
	repos := manyRepos(2)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	reset := t0.Add(time.Minute)
	for _, r := range repos {
		h.gh.protErr[r.Name] = &entity.RateLimitedError{ResetAt: reset}
	}
	var gate sync.WaitGroup
	gate.Add(2)
	h.gh.onProtect = func(string) { gate.Done(); gate.Wait() } // both checks are in flight together
	start(t, h, repos)

	if got := h.timer.scheduled(); len(got) != 1 {
		t.Fatalf("one replica schedules one kick, got %v", got)
	}
}

func TestDrain_AResetInThePastKicksAtOnce(t *testing.T) {
	t.Parallel()
	repos := manyRepos(1)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	h.gh.protErr["web"] = &entity.RateLimitedError{ResetAt: t0.Add(-time.Minute)}
	start(t, h, repos)
	if got := h.timer.scheduled(); len(got) != 1 || got[0] != 0 {
		t.Fatalf("expected an immediate kick, got %v", got)
	}
}

func TestDrain_ShuttingDownHandsTheCheckBackWithoutFailingIt(t *testing.T) {
	t.Parallel()
	repos := manyRepos(3)
	h := newHarnessWith([]Option{withConcurrency(1)}, repos...)
	prepare(h, repos)
	h.gh.protErr["web"] = context.Canceled
	h.gh.onProtect = func(string) { h.cancel() }
	start(t, h, repos)

	for _, r := range repos {
		c := h.store.check(r.ID)
		if c.Status != entity.ReadinessCheckPending || c.ErrorCode != "" {
			t.Fatalf("%s: a shutdown is not a failure, got %+v", r.Name, c)
		}
	}
	if len(h.timer.scheduled()) != 0 {
		t.Fatal("a shutdown schedules nothing")
	}
}

func TestKick_DoesNothingOnceTheServerIsShuttingDown(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.cancel()
	if err := h.uc.RequestReadinessCheck(context.Background(), 10, "ana"); err != nil {
		t.Fatal(err)
	}
	h.uc.wait()
	if h.store.count("claim") != 0 {
		t.Fatal("no drain after shutdown")
	}
}

func TestDrain_ARateLimitWithoutAResetTimeWaitsAMinuteInsteadOfSpinning(t *testing.T) {
	t.Parallel()
	repos := manyRepos(2)
	h := newHarnessWith(nil, repos...)
	prepare(h, repos)
	h.gh.protErr["web"] = entity.ErrRateLimited
	start(t, h, repos)

	if got := h.store.count("claim"); got != 1 {
		t.Fatalf("the loop must stop at the limit, claims: %d", got)
	}
	if got := h.timer.scheduled(); len(got) != 1 || got[0] != time.Minute {
		t.Fatalf("expected a kick in a minute, got %v", got)
	}
}
