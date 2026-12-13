package readiness

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// Dismissal says who marked an item "não se aplica" and when.
type Dismissal struct {
	ByLogin string
	At      time.Time
}

// ItemView is one checklist row of a repository: the finding plus what the catalog offers to fix it.
type ItemView struct {
	Key   entity.ReadinessItemKey
	State entity.ReadinessState
	// EvidencePath is the file that made the item done; empty otherwise.
	EvidencePath string
	// SuggestedPath, Template and DocsURL come from the catalog (service.ReadinessCatalog).
	SuggestedPath string
	Template      string
	DocsURL       string
	// Dismissal is set when the team dismissed the item; State is still what GitHub has.
	Dismissal *Dismissal
}

// View is a repository's whole checklist, fetched when its card flips.
type View struct {
	// Items holds every catalog item, in catalog order.
	Items []ItemView
	// Status and ErrorCode are the check's, as in ReadinessSummary.
	Status    entity.ReadinessCheckStatus
	ErrorCode string
	// Done, Applicable and Unknown are the ring's counts over Items.
	Done, Applicable, Unknown int
	// FinishedAt and ProtectionCheckedAt tell how fresh the findings are (zero when never).
	FinishedAt          time.Time
	ProtectionCheckedAt time.Time
}

// Readiness returns the repository's checklist for a user who follows it (entity.ErrNotFound
// otherwise, so a repository's existence is not leaked). When protection was read more than an
// hour ago, or never, and no check is queued or running, it queues one without making the
// answer wait for it.
func (uc *UseCase) Readiness(ctx context.Context, userID, repositoryID uint64) (View, error) {
	if err := uc.requireFollower(ctx, userID, repositoryID); err != nil {
		return View{}, err
	}
	ids := []uint64{repositoryID}
	items, err := uc.d.Store.ListReadinessItems(ctx, ids)
	if err != nil {
		return View{}, err
	}
	dismissals, err := uc.d.Store.ListReadinessDismissals(ctx, ids)
	if err != nil {
		return View{}, err
	}
	checks, err := uc.d.Store.ListReadinessChecks(ctx, ids)
	if err != nil {
		return View{}, err
	}
	activity, err := uc.d.Reviews.ReviewActivitySince(ctx, ids, uc.now().Add(-reviewWindow))
	if err != nil {
		return View{}, err
	}

	check, checked := checks[repositoryID]
	status := check.Status
	if !checked || needsCheck(check, uc.now()) {
		uc.requestInBackground(repositoryID)
		if status != entity.ReadinessCheckPending && status != entity.ReadinessCheckChecking {
			status = entity.ReadinessCheckPending // a check is on its way: tell the panel now
		}
	}

	fresh := freshReviewBot(items[repositoryID], activity[repositoryID])
	byKey := make(map[entity.ReadinessItemKey]entity.ReadinessItem, len(fresh))
	for _, it := range fresh {
		byKey[it.Key] = it
	}
	dismissedBy := make(map[entity.ReadinessItemKey]entity.ReadinessDismissal, len(dismissals[repositoryID]))
	for _, d := range dismissals[repositoryID] {
		dismissedBy[d.ItemKey] = d
	}
	view := View{
		Items: make([]ItemView, 0, len(service.ReadinessCatalog)), Status: status, ErrorCode: shownErrorCode(check),
		FinishedAt: check.FinishedAt, ProtectionCheckedAt: check.ProtectionCheckedAt,
	}
	for _, def := range service.ReadinessCatalog {
		stored, ok := byKey[def.Key]
		if !ok {
			stored = entity.ReadinessItem{Key: def.Key, State: entity.ReadinessUnknown}
		}
		row := ItemView{
			Key: def.Key, State: stored.State, EvidencePath: stored.EvidencePath,
			SuggestedPath: def.SuggestedPath, Template: def.Template, DocsURL: def.DocsURL,
		}
		if d, ok := dismissedBy[def.Key]; ok {
			row.Dismissal = &Dismissal{ByLogin: d.DismissedByLogin, At: d.DismissedAt}
		}
		view.Items = append(view.Items, row)
	}
	view.Done, view.Applicable, view.Unknown = service.ReadinessCounts(fresh, dismissedKeys(dismissals[repositoryID]))
	return view, nil
}

// needsCheck: protection was never read or is older than protectionMaxAge, and nothing is
// already queued or running for the repository.
func needsCheck(c entity.ReadinessCheck, now time.Time) bool {
	if c.Status == entity.ReadinessCheckPending || c.Status == entity.ReadinessCheckChecking {
		return false
	}
	return c.ProtectionCheckedAt.IsZero() || now.Sub(c.ProtectionCheckedAt) > protectionMaxAge
}

// requestInBackground queues a check on the server's context, so the request that noticed the
// stale reading does not wait for the queue and a canceled request does not drop it.
func (uc *UseCase) requestInBackground(repositoryID uint64) {
	uc.wg.Add(1)
	go func() {
		defer uc.wg.Done()
		if err := uc.RequestReadinessCheck(uc.base, repositoryID, ""); err != nil && uc.base.Err() == nil {
			slog.Warn("readiness: queueing a check failed", "repository_id", repositoryID, "error", err)
		}
	}()
}

// Dismiss marks an item "não se aplica" for the repository, shared by all its followers. Only a
// new dismissal is announced (the first one is kept), so a double click or a retry is quiet.
func (uc *UseCase) Dismiss(ctx context.Context, userID, repositoryID uint64, key entity.ReadinessItemKey) error {
	repo, user, err := uc.actor(ctx, userID, repositoryID, key)
	if err != nil {
		return err
	}
	changed, err := uc.d.Store.DismissReadinessItem(ctx, entity.ReadinessDismissal{
		RepositoryID: repositoryID, ItemKey: key, DismissedByUserID: user.ID,
		DismissedByLogin: user.Login, DismissedAt: uc.now().UTC(),
	})
	if err != nil || !changed {
		return err
	}
	return uc.announceDismissal(ctx, *repo, user.Login, key, entity.EventReadinessItemDismiss)
}

// Restore undoes a dismissal. Restoring what is not dismissed changes and announces nothing.
func (uc *UseCase) Restore(ctx context.Context, userID, repositoryID uint64, key entity.ReadinessItemKey) error {
	repo, user, err := uc.actor(ctx, userID, repositoryID, key)
	if err != nil {
		return err
	}
	changed, err := uc.d.Store.RestoreReadinessItem(ctx, repositoryID, key)
	if err != nil || !changed {
		return err
	}
	return uc.announceDismissal(ctx, *repo, user.Login, key, entity.EventReadinessItemRestored)
}

func (uc *UseCase) announceDismissal(ctx context.Context, repo entity.Repository, login string, key entity.ReadinessItemKey, typ string) error {
	if err := uc.publish(ctx, repo, typ, login, string(key), map[string]string{"item": string(key)}); err != nil {
		return err
	}
	return uc.publish(ctx, repo, entity.EventReadinessUpdated, "", "", nil)
}

// RequestCheck queues a check on behalf of a user who follows the repository ("Verificar de novo"),
// crediting them in the timeline.
func (uc *UseCase) RequestCheck(ctx context.Context, userID, repositoryID uint64) error {
	if err := uc.requireFollower(ctx, userID, repositoryID); err != nil {
		return err
	}
	user, err := uc.d.Users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	return uc.RequestReadinessCheck(ctx, repositoryID, user.Login)
}

// requireFollower is entity.ErrNotFound unless the user follows the repository.
func (uc *UseCase) requireFollower(ctx context.Context, userID, repositoryID uint64) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	follows, err := uc.d.Follows.IsFollowing(ctx, userID, repositoryID)
	if err != nil {
		return err
	}
	if !follows {
		return fmt.Errorf("%w: repository %d", entity.ErrNotFound, repositoryID)
	}
	return nil
}

// actor validates a dismissal request: the key, then the follow, and loads who and what.
func (uc *UseCase) actor(ctx context.Context, userID, repositoryID uint64, key entity.ReadinessItemKey) (*entity.Repository, *entity.User, error) {
	if err := uc.requireFollower(ctx, userID, repositoryID); err != nil {
		return nil, nil, err
	}
	if !knownKey(key) {
		return nil, nil, fmt.Errorf("%w: unknown readiness item %q", entity.ErrInvalidInput, key)
	}
	repo, err := uc.d.Repos.GetByID(ctx, repositoryID)
	if err != nil {
		return nil, nil, err
	}
	user, err := uc.d.Users.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	return repo, user, nil
}

func knownKey(key entity.ReadinessItemKey) bool {
	for _, def := range service.ReadinessCatalog {
		if def.Key == key {
			return true
		}
	}
	return false
}
