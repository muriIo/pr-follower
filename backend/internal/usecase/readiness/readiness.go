// Package readiness runs the repository readiness checklist (docs/implementation-plan.md §6): it
// works through a shared queue of checks, evaluates each repository's file tree, branch protection
// and stored reviews, stores the findings and announces only what changed. It also serves the
// panel: the ring counts of the workspace snapshot, the checklist of one repository, the team's
// dismissals and the "check again" action.
//
// The queue lives in Postgres, so any replica serves any request (ADR-0012): a replica that sees
// pending checks starts a drain loop of its own, and the store's claim keeps two replicas from
// taking the same check. Nothing here waits for a check; every entry point only queues and kicks.
package readiness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
)

const (
	// batchSize is how many checks one claim takes.
	batchSize = 10
	// defaultConcurrency is how many checks of a batch run at once: a check is a few GitHub calls, and
	// two keep a big workspace moving without spending the rate limit in a burst.
	defaultConcurrency = 2
	// staleClaim is how long a claimed check may stay "checking" before another claim can take it
	// (the replica running it died).
	staleClaim = 5 * time.Minute
	// protectionMaxAge is how old the protection reading may get before opening a repository's
	// checklist queues a fresh check.
	protectionMaxAge = time.Hour
	// reviewWindow is how far back stored reviews count for the review_bot item.
	reviewWindow = 30 * 24 * time.Hour
	// unknownReset is how long the drain waits when a rate limit does not say when it resets.
	unknownReset = time.Minute
	// finishTimeout bounds handing claims back and recording an end during shutdown.
	finishTimeout = 5 * time.Second
)

// Deps are the ports the use case works through.
type Deps struct {
	Repos      port.RepositoryRepository
	Store      port.ReadinessStore
	Reviews    port.ReviewActivityReader
	Trees      port.RepositoryTreeReader
	Protection port.BranchProtectionReader
	// App (optional) is tried first, so a check does not depend on a follower being signed in.
	App       port.InstallationTokenSource
	Tokens    port.UserTokenSource
	Followers port.RepositoryFollowers
	Follows   port.FollowChecker
	Users     port.UserRepository
	Events    port.EventPublisher
}

// Option adjusts a UseCase.
type Option func(*UseCase)

func withClock(now func() time.Time) Option { return func(uc *UseCase) { uc.now = now } }

func withConcurrency(n int) Option { return func(uc *UseCase) { uc.concurrency = n } }

func withAfter(after func(time.Duration, func()) func() bool) Option {
	return func(uc *UseCase) { uc.after = after }
}

// UseCase is the readiness checklist.
//
// replica-local: draining, resumeAt and the waitgroup only say whether THIS replica is already
// working through the queue (or has a kick scheduled for a rate limit's reset); the queue and
// every check's state are in the store, so another replica draining at the same time is safe.
type UseCase struct {
	base context.Context
	d    Deps
	now  func() time.Time
	// concurrency is how many checks of a batch run at once.
	concurrency int
	// after schedules f once d has passed and returns its stop; time.AfterFunc in production.
	after func(time.Duration, func()) func() bool

	mu       sync.Mutex
	draining bool
	again    bool
	resumeAt time.Time
	stopKick func() bool
	wg       sync.WaitGroup
}

var (
	_ port.ReadinessRequester     = (*UseCase)(nil)
	_ port.ReadinessSummaryReader = (*UseCase)(nil)
)

// New wires the use case. base is the server's lifetime: the drain loop runs on it, never on a
// request's context, and stops when it is canceled.
func New(base context.Context, d Deps, opts ...Option) *UseCase {
	uc := &UseCase{base: base, d: d, now: time.Now, concurrency: defaultConcurrency, after: func(d time.Duration, f func()) func() bool {
		return time.AfterFunc(d, f).Stop
	}}
	for _, opt := range opts {
		opt(uc)
	}
	return uc
}

func (uc *UseCase) wait() { uc.wg.Wait() }

// RequestReadinessCheck queues a check of the repository, crediting triggerLogin ("" for nobody in
// particular), and starts working through the queue. The status event goes out only when the
// status really changed: a check already pending or running is not announced twice (ADR-0011).
func (uc *UseCase) RequestReadinessCheck(ctx context.Context, repositoryID uint64, triggerLogin string) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	changed, err := uc.d.Store.EnqueueReadinessCheck(ctx, repositoryID, triggerLogin, uc.staleBefore(uc.now()))
	if err != nil {
		return err
	}
	if changed {
		repo, err := uc.d.Repos.GetByID(ctx, repositoryID)
		if err != nil {
			return err
		}
		if err := uc.publishStatus(ctx, *repo, entity.ReadinessCheckPending); err != nil {
			return err
		}
	}
	uc.kick()
	return nil
}

// EnsureReadinessChecks queues a first check for every given repository that never had one and
// starts the drain when anything among them is waiting. It runs on every workspace load, so it
// costs two queries on a quiet workspace and never waits for a check.
func (uc *UseCase) EnsureReadinessChecks(ctx context.Context, repositoryIDs []uint64) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if len(repositoryIDs) == 0 {
		return nil
	}
	queued, err := uc.d.Store.EnqueueMissingReadinessChecks(ctx, repositoryIDs)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range queued {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		repo, err := uc.d.Repos.GetByID(ctx, id)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, uc.publishStatus(ctx, *repo, entity.ReadinessCheckPending))
	}
	checks, err := uc.d.Store.ListReadinessChecks(ctx, repositoryIDs)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	stale := uc.staleBefore(uc.now())
	for _, c := range checks {
		if c.Status == entity.ReadinessCheckPending || (c.Status == entity.ReadinessCheckChecking && c.ClaimedAt.Before(stale)) {
			uc.kick()
			break
		}
	}
	return errors.Join(errs...)
}

func (uc *UseCase) staleBefore(now time.Time) time.Time { return now.Add(-staleClaim) }

// publish announces an event of the repository. Ids are unique per event so replicas appending the
// same kind of event for one repository never collide.
func (uc *UseCase) publish(ctx context.Context, repo entity.Repository, typ, actor, tag string, params map[string]string) error {
	now := uc.now().UTC()
	return uc.d.Events.Publish(ctx, entity.ActivityEvent{
		ID:             fmt.Sprintf("readiness-%s-%d-%s-%d", typ, repo.ID, tag, now.UnixNano()),
		Type:           typ,
		RepositoryID:   repo.ID,
		RepositoryName: repo.FullName,
		ActorLogin:     actor,
		Params:         params,
		OccurredAt:     now,
	})
}

func (uc *UseCase) publishStatus(ctx context.Context, repo entity.Repository, status entity.ReadinessCheckStatus) error {
	return uc.publish(ctx, repo, entity.EventReadinessStatus, "", string(status), map[string]string{"status": string(status)})
}

// kick starts the drain loop unless this replica already runs one. It never blocks: the loop runs
// on the server's context, not the request's.
func (uc *UseCase) kick() {
	uc.mu.Lock()
	if uc.base.Err() != nil {
		uc.mu.Unlock()
		return
	}
	if uc.draining {
		uc.again = true // the running loop looks once more before it stops, so this kick is not lost
		uc.mu.Unlock()
		return
	}
	uc.draining = true
	uc.wg.Add(1)
	uc.mu.Unlock()
	go func() {
		defer uc.wg.Done()
		uc.drain()
	}()
}

// drain claims batches until a claim returns none, a rate limit stops it or the server shuts down.
func (uc *UseCase) drain() {
	for {
		uc.drainOnce()
		uc.mu.Lock()
		if !uc.again || uc.base.Err() != nil {
			uc.draining, uc.again = false, false
			uc.mu.Unlock()
			return
		}
		uc.again = false
		uc.mu.Unlock()
	}
}

func (uc *UseCase) drainOnce() {
	for uc.base.Err() == nil {
		now := uc.now()
		claimed, err := uc.d.Store.ClaimReadinessChecks(uc.base, batchSize, now, uc.staleBefore(now))
		if err != nil {
			if uc.base.Err() == nil {
				slog.Error("readiness: claim failed", "error", err)
			}
			return
		}
		if len(claimed) == 0 {
			return
		}
		if limited := uc.runBatch(claimed); limited != nil {
			return
		}
	}
}
