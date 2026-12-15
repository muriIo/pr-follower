package webhook

import (
	"context"
	"errors"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// PushEventPayload is the part of GitHub's `push` webhook PR Follower uses.
type PushEventPayload struct {
	GitHubRepoID int64
	// Ref is the pushed ref, e.g. refs/heads/main.
	Ref           string
	DefaultBranch string
	// Deleted is a branch or tag deletion.
	Deleted bool
	// ChangedPaths are the files the push's commits added, modified or removed.
	ChangedPaths []string
	// Truncated means GitHub listed fewer commits than the push holds (it lists at most 20), so
	// ChangedPaths may be incomplete.
	Truncated bool
	// PusherLogin is the GitHub login of whoever pushed (the payload's sender): the readiness
	// timeline credits them when the push completes a checklist item.
	PusherLogin string
}

// PushIngestUseCase keeps the cached CODEOWNERS current: a push to the default branch that may
// have changed it makes the rules be read again. When wired, it also queues a readiness check for
// a push that may have changed the repository's checklist.
type PushIngestUseCase struct {
	repoRepo  port.RepositoryRepository
	refresher port.CodeownersRefresher
	readiness port.ReadinessRequester
}

// PushOption adds an optional collaborator to the push ingest.
type PushOption func(*PushIngestUseCase)

// WithReadinessRequester has a push that may change the repository's readiness checklist queue a
// check. Without it (nil) the feature is simply not wired and pushes only refresh CODEOWNERS.
func WithReadinessRequester(r port.ReadinessRequester) PushOption {
	return func(uc *PushIngestUseCase) { uc.readiness = r }
}

func NewPushIngestUseCase(repoRepo port.RepositoryRepository, refresher port.CodeownersRefresher, opts ...PushOption) *PushIngestUseCase {
	uc := &PushIngestUseCase{repoRepo: repoRepo, refresher: refresher}
	for _, opt := range opts {
		opt(uc)
	}
	return uc
}

// IngestPushEvent refreshes the repository's CODEOWNERS when the push is to its default branch and
// touches a CODEOWNERS path (or may, when GitHub truncated the commit list), and queues a readiness
// check when it touches a checklist path (or may). Anything else is ignored. A refresh or a queueing
// that fails fails the delivery, so it shows as failed on GitHub and can be
// redelivered: refreshing converges (ADR-0011).
func (uc *PushIngestUseCase) IngestPushEvent(ctx context.Context, p PushEventPayload) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	repo, err := uc.repoRepo.GetByGitHubRepoID(ctx, p.GitHubRepoID)
	if errors.Is(err, entity.ErrNotFound) {
		return nil // not a repository anyone follows
	}
	if err != nil {
		return err
	}

	defaultBranch := p.DefaultBranch
	if defaultBranch == "" {
		defaultBranch = repo.DefaultBranch
	}
	if p.Deleted || defaultBranch == "" || p.Ref != "refs/heads/"+defaultBranch {
		return nil
	}
	// The two decisions are independent: a push may need the rules re-read, the checklist re-checked,
	// both or neither. Neither failure hides the other, and either one fails the delivery.
	var errs []error
	if p.Truncated || touchesCodeowners(p.ChangedPaths) {
		errs = append(errs, uc.refresher.RefreshCodeowners(ctx, *repo))
	}
	if uc.readiness != nil && (p.Truncated || service.TouchesReadiness(p.ChangedPaths)) {
		errs = append(errs, uc.readiness.RequestReadinessCheck(ctx, repo.ID, p.PusherLogin))
	}
	return errors.Join(errs...)
}

func touchesCodeowners(paths []string) bool {
	for _, path := range paths {
		if service.IsCodeownersPath(path) {
			return true
		}
	}
	return false
}
