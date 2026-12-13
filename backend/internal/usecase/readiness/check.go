package readiness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// ErrNoReader means neither the GitHub App nor any follower could read the repository right now.
// It wraps entity.ErrForbidden (ADR-0013): to the panel it is "GitHub does not let us read this".
var ErrNoReader = fmt.Errorf("%w: nobody can read the repository", entity.ErrForbidden)

// errTokenUnusable: this credential cannot read the repository; try the next one.
var errTokenUnusable = errors.New("token cannot read the repository")

// runBatch checks the claimed repositories, uc.concurrency at a time. A rate limit or a shutdown
// stops it: the check that hit it goes back to the queue as pending, and so does every claim not
// yet started, so another drain (or replica) takes them up. It returns the rate limit, if any.
func (uc *UseCase) runBatch(claimed []entity.ReadinessCheck) *entity.RateLimitedError {
	var (
		mu      sync.Mutex
		next    int
		stopped bool
		limited *entity.RateLimitedError
		wg      sync.WaitGroup
	)
	for range min(uc.concurrency, len(claimed)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if stopped || next >= len(claimed) || uc.base.Err() != nil {
					mu.Unlock()
					return
				}
				c := claimed[next]
				next++
				mu.Unlock()

				err := uc.process(uc.base, c)
				if err == nil {
					continue
				}
				mu.Lock()
				stopped = true
				var rl *entity.RateLimitedError
				if errors.Is(err, entity.ErrRateLimited) {
					if !errors.As(err, &rl) {
						rl = &entity.RateLimitedError{ResetAt: uc.now().Add(unknownReset)} // no reset time given
					}
					if limited == nil || rl.ResetAt.Before(limited.ResetAt) {
						limited = rl
					}
				}
				mu.Unlock()
				return
			}
		}()
	}
	wg.Wait()
	for _, c := range claimed[min(next, len(claimed)):] {
		uc.finish(nil, c, entity.ReadinessCheckPending, "")
	}
	if limited != nil {
		uc.resumeAfter(limited.ResetAt)
	}
	return limited
}

// resumeAfter schedules one kick of this replica's drain at the time a rate limit resets. A kick
// already scheduled for an earlier time stands; one for a later time is replaced.
func (uc *UseCase) resumeAfter(at time.Time) {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	if uc.stopKick != nil && !uc.resumeAt.After(at) {
		return
	}
	if uc.stopKick != nil {
		uc.stopKick()
	}
	uc.resumeAt = at
	uc.stopKick = uc.after(max(at.Sub(uc.now()), 0), func() {
		uc.mu.Lock()
		uc.stopKick, uc.resumeAt = nil, time.Time{}
		uc.mu.Unlock()
		uc.kick()
	})
}

// process runs one claimed check to its end and records it: done, or failed with the error's code.
// A rate limit or a shutdown is not the repository's failure: the check goes back to pending and
// the error is returned so the batch stops.
func (uc *UseCase) process(ctx context.Context, c entity.ReadinessCheck) error {
	repo, err := uc.d.Repos.GetByID(ctx, c.RepositoryID)
	if err != nil {
		return uc.fail(nil, c, err)
	}
	if err := uc.publishStatus(ctx, *repo, entity.ReadinessCheckChecking); err != nil {
		slog.Warn("readiness: status event failed", "repository_id", c.RepositoryID, "error", err)
	}
	finished, err := uc.evaluate(ctx, *repo, c)
	if err != nil {
		return uc.fail(repo, c, err)
	}
	uc.finish(repo, finished, entity.ReadinessCheckDone, "")
	return nil
}

// fail records a check that ended in err, or hands it back when err only says "not now".
func (uc *UseCase) fail(repo *entity.Repository, c entity.ReadinessCheck, err error) error {
	if errors.Is(err, entity.ErrRateLimited) || uc.base.Err() != nil {
		uc.finish(repo, c, entity.ReadinessCheckPending, "")
		return err
	}
	slog.Warn("readiness: check failed", "repository_id", c.RepositoryID, "error", err)
	uc.finish(repo, c, entity.ReadinessCheckFailed, errorCode(err))
	return nil
}

// finish records how a claimed check ended, even while the server shuts down, and announces the
// final status only when the store says the check really moved (a check re-queued or re-claimed
// meanwhile wins, silently: ADR-0011). repo is nil when it could not be loaded.
func (uc *UseCase) finish(repo *entity.Repository, c entity.ReadinessCheck, status entity.ReadinessCheckStatus, code string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(uc.base), finishTimeout)
	defer cancel()
	claimedAt := c.ClaimedAt
	c.Status, c.ErrorCode = status, code
	if status == entity.ReadinessCheckDone || status == entity.ReadinessCheckFailed {
		c.FinishedAt = uc.now().UTC()
	}
	changed, err := uc.d.Store.FinishReadinessCheck(ctx, c, claimedAt)
	if err != nil {
		slog.Error("readiness: recording the end of a check failed", "repository_id", c.RepositoryID, "error", err)
		return
	}
	if !changed {
		return
	}
	if repo == nil {
		loaded, err := uc.d.Repos.GetByID(ctx, c.RepositoryID)
		if err != nil {
			return
		}
		repo = loaded
	}
	if err := uc.publishStatus(ctx, *repo, status); err != nil {
		slog.Warn("readiness: status event failed", "repository_id", c.RepositoryID, "error", err)
	}
}

// evaluate reads GitHub, stores the findings and announces what changed. It returns the check as
// it should be recorded when done: the SHA its file items were read at and when protection was read.
func (uc *UseCase) evaluate(ctx context.Context, repo entity.Repository, c entity.ReadinessCheck) (entity.ReadinessCheck, error) {
	if err := ctx.Err(); err != nil {
		return c, context.Cause(ctx)
	}
	activity, err := uc.d.Reviews.ReviewActivitySince(ctx, []uint64{repo.ID}, uc.now().Add(-reviewWindow))
	if err != nil {
		return c, err
	}
	var items []entity.ReadinessItem
	var sha string
	err = uc.withToken(ctx, repo, func(token string) error {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		protection, err := uc.d.Protection.ReadBranchProtection(ctx, token, repo.Owner, repo.Name, repo.DefaultBranch)
		if err != nil {
			return classify(err)
		}
		if protection.HeadSHA != "" && protection.HeadSHA == c.CheckedSHA {
			stored, ok, err := uc.storedFileItems(ctx, repo.ID)
			if err != nil {
				return err
			}
			if ok {
				items, sha = refresh(stored, protection, activity[repo.ID]), c.CheckedSHA
				return nil
			}
		}
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		tree, err := uc.d.Trees.ReadTree(ctx, token, repo.Owner, repo.Name, repo.DefaultBranch)
		if err != nil {
			return classify(err)
		}
		items = service.EvaluateReadiness(tree, protection, activity[repo.ID])
		if sha = protection.HeadSHA; sha == "" {
			sha = tree.SHA
		}
		return nil
	})
	if err != nil {
		return c, err
	}

	changes, err := uc.d.Store.SaveReadinessItems(ctx, repo.ID, items)
	if err != nil {
		return c, err
	}
	uc.announce(ctx, repo, c.TriggerLogin, changes)
	c.CheckedSHA, c.ProtectionCheckedAt = sha, uc.now().UTC()
	return c, nil
}

// storedFileItems returns the stored items when every catalog item is there, so reusing them
// leaves nothing blank; a partial set (an older catalog) is read from the tree instead.
func (uc *UseCase) storedFileItems(ctx context.Context, repoID uint64) (map[entity.ReadinessItemKey]entity.ReadinessItem, bool, error) {
	all, err := uc.d.Store.ListReadinessItems(ctx, []uint64{repoID})
	if err != nil {
		return nil, false, err
	}
	byKey := map[entity.ReadinessItemKey]entity.ReadinessItem{}
	for _, it := range all[repoID] {
		byKey[it.Key] = it
	}
	for _, def := range service.ReadinessCatalog {
		if _, ok := byKey[def.Key]; !ok {
			return nil, false, nil
		}
	}
	return byKey, true, nil
}

// refresh keeps the stored file items and re-evaluates the two that do not come from the tree:
// branch protection and the review bot.
func refresh(stored map[entity.ReadinessItemKey]entity.ReadinessItem, protection entity.BranchProtection, activity entity.ReviewActivity) []entity.ReadinessItem {
	fresh := map[entity.ReadinessItemKey]entity.ReadinessItem{}
	for _, it := range service.EvaluateReadiness(entity.RepositoryTree{}, protection, activity) {
		fresh[it.Key] = it
	}
	items := make([]entity.ReadinessItem, 0, len(service.ReadinessCatalog))
	for _, def := range service.ReadinessCatalog {
		if def.Key == entity.ReadinessBranchProtection || def.Key == entity.ReadinessReviewBot {
			items = append(items, fresh[def.Key])
			continue
		}
		items = append(items, stored[def.Key])
	}
	return items
}

// announce publishes what a save changed. Only an item that went missing to done (credited to
// whoever caused the check) or done to missing reaches the timeline: a first reading, and
// anything involving unknown or not applicable, is not news. Events are best effort: a failure
// to announce never fails a check whose findings are already stored, since a retry would find
// nothing changed and announce nothing anyway.
func (uc *UseCase) announce(ctx context.Context, repo entity.Repository, trigger string, changes []entity.ReadinessChange) {
	if len(changes) == 0 {
		return
	}
	events := []func() error{func() error {
		return uc.publish(ctx, repo, entity.EventReadinessUpdated, "", "", nil)
	}}
	for _, ch := range changes {
		switch {
		case ch.From == entity.ReadinessMissing && ch.To == entity.ReadinessDone:
			events = append(events, func() error {
				return uc.publish(ctx, repo, entity.EventReadinessItemDone, trigger, string(ch.Key),
					map[string]string{"item": string(ch.Key), "path": ch.EvidencePath})
			})
		case ch.From == entity.ReadinessDone && ch.To == entity.ReadinessMissing:
			events = append(events, func() error {
				return uc.publish(ctx, repo, entity.EventReadinessItemMissing, "", string(ch.Key),
					map[string]string{"item": string(ch.Key)})
			})
		}
	}
	for _, publish := range events {
		if err := publish(); err != nil {
			slog.Warn("readiness: event failed", "repository_id", repo.ID, "error", err)
		}
	}
}

// withToken runs read with the app's installation token, then each follower's token, until one
// can read: "this token cannot read, try the next" is errTokenUnusable (the same order and
// semantics as the CODEOWNERS refresh). Any other error stops the search.
func (uc *UseCase) withToken(ctx context.Context, repo entity.Repository, read func(token string) error) error {
	if uc.d.App != nil && repo.InstallationID != 0 {
		if token, err := uc.d.App.InstallationToken(ctx, repo.InstallationID); err == nil {
			if err := read(token); !errors.Is(err, errTokenUnusable) {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
	}
	followers, err := uc.d.Followers.ListFollowerIDs(ctx, repo.ID)
	if err != nil {
		return err
	}
	for _, userID := range followers {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		token, err := uc.d.Tokens.AccessToken(ctx, userID)
		if err != nil {
			continue // signed out, or the refresh token expired
		}
		if err := read(token); !errors.Is(err, errTokenUnusable) {
			return err
		}
	}
	return fmt.Errorf("%w: %s", ErrNoReader, repo.FullName)
}

// classify turns a refused credential into errTokenUnusable and leaves every other error as it is.
func classify(err error) error {
	if errors.Is(err, entity.ErrUnauthorized) || errors.Is(err, entity.ErrForbidden) {
		return errTokenUnusable
	}
	return err
}

// errorCode is the code the HTTP layer sends the SPA for err (handler.go statusAndCode), so a
// failed check shows the same message as the same failure in a request. Kinds the SPA has no
// text for are "internal".
func errorCode(err error) string {
	switch kind := entity.ErrorKindOf(err); kind {
	case "":
		return ""
	case "operation_canceled":
		return "canceled"
	case "timeout", "error":
		return "internal"
	default:
		return kind
	}
}
