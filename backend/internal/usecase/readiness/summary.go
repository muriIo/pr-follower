package readiness

import (
	"context"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// ReadinessSummaries gives the workspace snapshot each repository's ring: counts over the stored
// items (review_bot evaluated fresh from the stored reviews), minus the team's dismissals, and the
// check's status. A repository never checked is absent. It is four queries however many
// repositories are asked about, and never calls GitHub.
func (uc *UseCase) ReadinessSummaries(ctx context.Context, repositoryIDs []uint64) (map[uint64]entity.ReadinessSummary, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	out := map[uint64]entity.ReadinessSummary{}
	if len(repositoryIDs) == 0 {
		return out, nil
	}
	items, err := uc.d.Store.ListReadinessItems(ctx, repositoryIDs)
	if err != nil {
		return nil, err
	}
	dismissals, err := uc.d.Store.ListReadinessDismissals(ctx, repositoryIDs)
	if err != nil {
		return nil, err
	}
	checks, err := uc.d.Store.ListReadinessChecks(ctx, repositoryIDs)
	if err != nil {
		return nil, err
	}
	activity, err := uc.d.Reviews.ReviewActivitySince(ctx, repositoryIDs, uc.now().Add(-reviewWindow))
	if err != nil {
		return nil, err
	}
	for _, id := range repositoryIDs {
		check, ok := checks[id]
		if !ok {
			continue
		}
		done, applicable, unknown := service.ReadinessCounts(freshReviewBot(items[id], activity[id]), dismissedKeys(dismissals[id]))
		out[id] = entity.ReadinessSummary{
			Done: done, Applicable: applicable, Unknown: unknown, Status: check.Status, ErrorCode: shownErrorCode(check),
		}
	}
	return out, nil
}

// freshReviewBot replaces the stored review_bot item with one evaluated from the reviews stored
// now: reviews arrive by webhook without a check, so the stored copy is only as old as the last
// check. Items the check never stored stay absent.
func freshReviewBot(stored []entity.ReadinessItem, activity entity.ReviewActivity) []entity.ReadinessItem {
	items := make([]entity.ReadinessItem, len(stored))
	copy(items, stored)
	for i, it := range items {
		if it.Key != entity.ReadinessReviewBot {
			continue
		}
		for _, fresh := range service.EvaluateReadiness(entity.RepositoryTree{}, entity.BranchProtection{}, activity) {
			if fresh.Key == entity.ReadinessReviewBot {
				items[i] = fresh
			}
		}
	}
	return items
}

func dismissedKeys(ds []entity.ReadinessDismissal) map[entity.ReadinessItemKey]bool {
	keys := make(map[entity.ReadinessItemKey]bool, len(ds))
	for _, d := range ds {
		keys[d.ItemKey] = true
	}
	return keys
}

// shownErrorCode is the check's error code while it is failed, and "" otherwise: the queue keeps
// the last failure's code when a check is queued again, which must not read as a current failure.
func shownErrorCode(check entity.ReadinessCheck) string {
	if check.Status != entity.ReadinessCheckFailed {
		return ""
	}
	return check.ErrorCode
}
