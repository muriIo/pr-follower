package persistence_test

import (
	"context"
	"database/sql"
	"math/rand"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/database"
)

// These tests model several API replicas against one Postgres: every replica has its own *sql.DB
// (its own connections) and its own ReadinessStore, as separate processes would. They need a real
// Postgres (row locks and READ COMMITTED re-checks are what make the claim safe), so they skip
// without TEST_DATABASE_URL.

const simStaleAfter = 40 * time.Millisecond

func replicaStores(t *testing.T, n int) ([]*sql.DB, []*persistence.ReadinessStore) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	dbs := make([]*sql.DB, n)
	stores := make([]*persistence.ReadinessStore, n)
	for i := range dbs {
		db, err := database.Connect(context.Background(), database.Options{DSN: dsn, MaxOpenConns: 4, MaxIdleConns: 2})
		if err != nil {
			t.Fatalf("replica %d: connect: %v", i, err)
		}
		t.Cleanup(func() { _ = db.Close() })
		dbs[i], stores[i] = db, persistence.NewReadinessStore(db)
	}
	return dbs, stores
}

func usec(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// The simulation's record. start/end are ticks of one counter taken just before and after each call,
// so "a.end < b.start" means a had returned before b was called.
type simClaim struct {
	repo        uint64
	at          time.Time
	staleBefore time.Time
	attempts    int
	start, end  int64
}
type simFinish struct {
	repo       uint64
	claimedAt  time.Time
	status     entity.ReadinessCheckStatus
	ok         bool
	start, end int64
}
type simEnqueue struct {
	repo        uint64
	staleBefore time.Time
	changed     bool
	start, end  int64
}
type simLog struct {
	tick      atomic.Int64
	mu        sync.Mutex
	claims    []simClaim
	finishes  []simFinish
	enqueues  []simEnqueue
	missing   map[uint64]int
	emptyHits atomic.Int64
	lastNow   atomic.Int64
}

// now is a clock that never gives two callers the same microsecond. A claim is identified by its
// claimed_at (the port's contract), so two claims of one row at the very same microsecond could not
// be told apart by the record; real replicas would have to hit the same microsecond and a re-queue
// in between for that to matter.
func (l *simLog) now() time.Time {
	for {
		last := l.lastNow.Load()
		next := max(time.Now().UnixMicro(), last+1)
		if l.lastNow.CompareAndSwap(last, next) {
			return time.UnixMicro(next).UTC()
		}
	}
}

func (l *simLog) replica(ctx context.Context, t *testing.T, store *persistence.ReadinessStore, seed int64, chaos *atomic.Bool) {
	rng := rand.New(rand.NewSource(seed))
	for ctx.Err() == nil {
		now := l.now()
		stale := now.Add(-simStaleAfter)
		start := l.tick.Add(1)
		got, err := store.ClaimReadinessChecks(context.Background(), 1+rng.Intn(5), now, stale)
		end := l.tick.Add(1)
		if err != nil {
			t.Errorf("claim: %v", err)
			return
		}
		if len(got) == 0 {
			l.emptyHits.Add(1)
			time.Sleep(time.Millisecond)
			continue
		}
		l.mu.Lock()
		for _, c := range got {
			l.claims = append(l.claims, simClaim{repo: c.RepositoryID, at: c.ClaimedAt, staleBefore: usec(stale), attempts: c.Attempts, start: start, end: end})
		}
		l.mu.Unlock()
		for _, c := range got {
			time.Sleep(time.Duration(rng.Intn(3)) * time.Millisecond)
			roll := rng.Intn(100)
			if !chaos.Load() {
				roll %= 80 // only done and failed once the load stops
			}
			c.FinishedAt = time.Now().UTC()
			switch {
			case roll < 70:
				c.Status = entity.ReadinessCheckDone
			case roll < 80:
				c.Status, c.ErrorCode = entity.ReadinessCheckFailed, "github_forbidden"
			case roll < 88:
				c.Status = entity.ReadinessCheckPending // handed back
			case roll < 95:
				continue // the replica died holding the claim
			default:
				time.Sleep(2 * simStaleAfter) // so slow that its claim goes stale
				c.Status = entity.ReadinessCheckDone
			}
			fs := l.tick.Add(1)
			ok, err := store.FinishReadinessCheck(context.Background(), c, c.ClaimedAt)
			fe := l.tick.Add(1)
			if err != nil {
				t.Errorf("finish: %v", err)
				return
			}
			l.mu.Lock()
			l.finishes = append(l.finishes, simFinish{repo: c.RepositoryID, claimedAt: c.ClaimedAt, status: c.Status, ok: ok, start: fs, end: fe})
			l.mu.Unlock()
		}
	}
}

func (l *simLog) enqueuer(ctx context.Context, t *testing.T, store *persistence.ReadinessStore, repos []uint64, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	for ctx.Err() == nil {
		repo := repos[rng.Intn(len(repos))]
		now := l.now()
		stale := now.Add(-simStaleAfter) // a claim older than that may be re-queued...
		if rng.Intn(2) == 0 {
			stale = now.Add(-time.Hour) // ...or no claim is ever stale: only finished checks move
		}
		s := l.tick.Add(1)
		changed, err := store.EnqueueReadinessCheck(context.Background(), repo, "ana", stale)
		e := l.tick.Add(1)
		if err != nil {
			t.Errorf("enqueue: %v", err)
			return
		}
		l.mu.Lock()
		l.enqueues = append(l.enqueues, simEnqueue{repo: repo, staleBefore: usec(stale), changed: changed, start: s, end: e})
		l.mu.Unlock()
		time.Sleep(time.Duration(rng.Intn(2)) * time.Millisecond)
	}
}

func TestReadinessStore_ReplicasKeepTheQueueInvariantsUnderContention(t *testing.T) {
	const (
		replicas  = 5
		enqueuers = 3
		repoCount = 240
		loadTime  = 3 * time.Second
	)
	dbs, stores := replicaStores(t, replicas+enqueuers+2)
	emptyReadinessQueue(t, dbs[0])
	repos := readinessRepos(t, dbs[0], repoCount)
	began := time.Now()

	log := &simLog{missing: map[uint64]int{}}
	var chaos atomic.Bool
	chaos.Store(true)
	var replicaWG, otherWG sync.WaitGroup
	replicaCtx, stopReplicas := context.WithCancel(context.Background())
	defer func() { stopReplicas(); replicaWG.Wait() }() // also when a Fatal ends the test early
	enqueueCtx, stopEnqueuers := context.WithTimeout(context.Background(), loadTime)
	defer stopEnqueuers()

	for i := 0; i < replicas; i++ {
		replicaWG.Add(1)
		go func() {
			defer replicaWG.Done()
			log.replica(replicaCtx, t, stores[i], int64(i)+time.Now().UnixNano(), &chaos)
		}()
	}
	for i := 0; i < enqueuers; i++ {
		otherWG.Add(1)
		go func() {
			defer otherWG.Done()
			log.enqueuer(enqueueCtx, t, stores[replicas+i], repos, int64(i)+time.Now().UnixNano())
		}()
	}
	for i := 0; i < 2; i++ { // two replicas making the first rows at once: each repository goes to one of them
		otherWG.Add(1)
		go func() {
			defer otherWG.Done()
			shuffled := append([]uint64(nil), repos...)
			rand.New(rand.NewSource(time.Now().UnixNano())).Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
			for from := 0; from < len(shuffled); from += 40 {
				to := min(from+40, len(shuffled))
				got, err := stores[replicas+enqueuers+i].EnqueueMissingReadinessChecks(context.Background(), shuffled[from:to])
				if err != nil {
					t.Errorf("enqueue missing: %v", err)
					return
				}
				log.mu.Lock()
				for _, id := range got {
					log.missing[id]++
				}
				log.mu.Unlock()
			}
		}()
	}

	otherWG.Wait() // the load ends: no more re-queues, and the replicas stop failing on purpose
	chaos.Store(false)
	deadline := time.Now().Add(40 * time.Second)
	for {
		rows, err := stores[0].ListReadinessChecks(context.Background(), repos)
		if err != nil {
			t.Fatal(err)
		}
		drained := len(rows) == len(repos)
		for _, r := range rows {
			if r.Status != entity.ReadinessCheckDone && r.Status != entity.ReadinessCheckFailed {
				drained = false
			}
		}
		if drained {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the queue did not drain: %d rows of %d, nothing may be lost", len(rows), len(repos))
		}
		time.Sleep(25 * time.Millisecond)
	}
	stopReplicas()
	replicaWG.Wait()
	if t.Failed() {
		return
	}

	// A replica gets an empty claim only when nothing is claimable: nothing is left now.
	for i := 0; i < replicas; i++ {
		got, err := stores[i].ClaimReadinessChecks(context.Background(), 5, time.Now().UTC().Add(time.Hour), time.Now().UTC().Add(time.Hour-time.Minute))
		if err != nil || len(got) != 0 {
			t.Fatalf("replica %d claimed %d after the drain, err %v", i, len(got), err)
		}
	}

	finals, err := stores[0].ListReadinessChecks(context.Background(), repos)
	if err != nil {
		t.Fatal(err)
	}
	verifyQueueInvariants(t, log, repos, finals)
	okFinishes := 0
	for _, f := range log.finishes {
		if f.ok {
			okFinishes++
		}
	}
	changedEnq := 0
	for _, e := range log.enqueues {
		if e.changed {
			changedEnq++
		}
	}
	t.Logf("%d repositories, %d replicas, %d claims, %d finishes (%d applied), %d enqueues (%d changed), %d empty claims, %v",
		repoCount, replicas, len(log.claims), len(log.finishes), okFinishes, len(log.enqueues), changedEnq, log.emptyHits.Load(), time.Since(began).Round(time.Millisecond))
}

type claimKey struct {
	repo uint64
	us   int64
}

func verifyQueueInvariants(t *testing.T, l *simLog, repos []uint64, finals map[uint64]entity.ReadinessCheck) {
	t.Helper()
	byRepo := map[uint64][]simClaim{}
	for _, c := range l.claims {
		byRepo[c.repo] = append(byRepo[c.repo], c)
	}
	changedBy := map[uint64][]simEnqueue{}
	for _, e := range l.enqueues {
		if e.changed {
			changedBy[e.repo] = append(changedBy[e.repo], e)
		}
	}
	finishOf := map[claimKey]simFinish{}
	for _, f := range l.finishes {
		finishOf[claimKey{f.repo, f.claimedAt.UnixMicro()}] = f
	}
	handedBack := map[uint64]int{}
	for _, f := range l.finishes {
		if f.ok && f.status == entity.ReadinessCheckPending {
			handedBack[f.repo]++
		}
	}
	violations := 0
	fail := func(format string, args ...any) {
		violations++
		if violations <= 10 {
			t.Errorf(format, args...)
		}
	}

	for _, repo := range repos {
		claims := byRepo[repo]
		// The row's own counter orders its claims: the time a replica passes in is taken before its call,
		// so a delayed replica can win the row with an earlier time than the previous holder's.
		sort.Slice(claims, func(i, j int) bool { return claims[i].attempts < claims[j].attempts })
		if n := l.missing[repo]; n > 1 {
			fail("repository %d: EnqueueMissing queued it %d times", repo, n)
		}
		staleDirect := 0
		for i, c := range claims {
			// Nothing is lost or counted twice: attempts is the number of claims of the row, in order.
			if c.attempts != i+1 {
				fail("repository %d: claim %d at %v reports attempts %d", repo, i+1, c.at, c.attempts)
			}
			for _, other := range claims[:i] {
				if c.at.Equal(other.at) {
					fail("repository %d: two replicas hold the same claim %v", repo, c.at)
				}
			}
			if i > 0 {
				prev := claims[i-1]
				fo, ended := finishOf[claimKey{repo, prev.at.UnixMicro()}]
				ended = ended && fo.ok
				stale := c.staleBefore.After(prev.at)
				if stale && !ended {
					staleDirect++
				}
				justified := stale
				if ended && fo.start < c.end {
					if fo.status == entity.ReadinessCheckPending {
						justified = true
					}
					for _, e := range changedBy[repo] {
						if e.end > fo.start && e.start < c.end {
							justified = true
						}
					}
				}
				// Re-queued while stale, then claimed. A call's effect lands somewhere between its start
				// and end, so overlapping calls count as possibly ordered either way.
				for _, e := range changedBy[repo] {
					if e.end > prev.start && e.start < c.end && e.staleBefore.After(prev.at) {
						justified = true
					}
				}
				if !justified {
					fail("repository %d: claimed at %v while the claim at %v was still live and the check not pending", repo, c.at, prev.at)
				}
			}

			// A finish applies only to the current claim.
			f, finished := finishOf[claimKey{repo, c.at.UnixMicro()}]
			if !finished {
				continue
			}
			superseded := false
			if f.ok {
				for _, c2 := range claims[i+1:] {
					if c2.end < f.start {
						fail("repository %d: finish of claim %v applied after the row was claimed again", repo, c.at)
					}
				}
				for _, e := range changedBy[repo] {
					if e.start > c.end && e.end < f.start {
						fail("repository %d: finish of claim %v applied after the check was re-queued", repo, c.at)
					}
				}
				continue
			}
			for _, c2 := range claims[i+1:] {
				if c2.start < f.end && c2.staleBefore.After(c.at) {
					superseded = true
				}
			}
			for _, e := range changedBy[repo] {
				if e.end > c.start && e.start < f.end && e.staleBefore.After(c.at) {
					superseded = true
				}
			}
			if !superseded {
				fail("repository %d: finish of claim %v was refused though nobody legitimately took the row", repo, c.at)
			}
		}

		created := l.missing[repo] + len(changedBy[repo]) + handedBack[repo]
		if len(claims) > created+staleDirect {
			fail("repository %d: %d claims but only %d times pending (%d stale takeovers)", repo, len(claims), created, staleDirect)
		}
		final := finals[repo]
		if final.Status != entity.ReadinessCheckDone && final.Status != entity.ReadinessCheckFailed {
			fail("repository %d ended %q", repo, final.Status)
		}
		if final.Attempts != len(claims) {
			fail("repository %d: attempts %d but %d successful claims", repo, final.Attempts, len(claims))
		}
	}
}

// Two replicas racing to take the same stale claim: exactly one wins, and the replica that held it
// finds its finish refused.
func TestReadinessStore_StaleReclaimRaceHasOneWinner(t *testing.T) {
	const rounds, racers = 120, 4
	dbs, stores := replicaStores(t, racers)
	emptyReadinessQueue(t, dbs[0])
	repos := readinessRepos(t, dbs[0], rounds)
	t0 := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	for round, repo := range repos {
		if _, err := stores[0].EnqueueReadinessCheck(ctx, repo, "", t0); err != nil {
			t.Fatal(err)
		}
		old, err := stores[0].ClaimReadinessChecks(ctx, 1, t0, t0.Add(-time.Minute))
		if err != nil || len(old) != 1 || old[0].RepositoryID != repo {
			t.Fatalf("round %d: first claim = %+v, %v", round, old, err)
		}
		later := t0.Add(time.Duration(round+1) * time.Hour)
		var start, done sync.WaitGroup
		start.Add(1)
		results := make([][]entity.ReadinessCheck, racers)
		for r := 0; r < racers; r++ {
			done.Add(1)
			go func() {
				defer done.Done()
				start.Wait()
				// Each racer would take anything claimable; only this row is, so who gets it is the race.
				got, err := stores[r].ClaimReadinessChecks(ctx, 5, later.Add(time.Duration(r)*time.Microsecond), later.Add(-5*time.Minute))
				if err != nil {
					t.Errorf("claim: %v", err)
				}
				results[r] = got
			}()
		}
		start.Done()
		done.Wait()
		winners := 0
		var won entity.ReadinessCheck
		for _, got := range results {
			for _, c := range got {
				if c.RepositoryID == repo {
					winners++
					won = c
				}
			}
		}
		if winners != 1 {
			t.Fatalf("round %d: %d replicas took the stale claim, want exactly 1", round, winners)
		}
		stale := old[0]
		stale.Status = entity.ReadinessCheckDone
		if ok, err := stores[0].FinishReadinessCheck(ctx, stale, old[0].ClaimedAt); err != nil || ok {
			t.Fatalf("round %d: the old claimant's finish = %v, %v; want refused", round, ok, err)
		}
		won.Status = entity.ReadinessCheckDone
		if ok, err := stores[1].FinishReadinessCheck(ctx, won, won.ClaimedAt); err != nil || !ok {
			t.Fatalf("round %d: the winner's finish = %v, %v", round, ok, err)
		}
		if won.Attempts != 2 {
			t.Fatalf("round %d: attempts = %d, want 2", round, won.Attempts)
		}
	}
}
