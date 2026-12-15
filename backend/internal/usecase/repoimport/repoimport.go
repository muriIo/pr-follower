// Package repoimport lets a signed-in user follow repositories reachable through the GitHub App,
// the Vercel-style import flow of ADR-0010. GitHub is asked, with the user's own token, which
// installations and repositories they can reach; nothing the browser sends is trusted.
package repoimport

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// ImportableRepository is a repository the user can import, with their follow state.
type ImportableRepository struct {
	entity.InstallationRepository
	Followed     bool   `json:"followed"`
	RepositoryID uint64 `json:"repository_id,omitempty"`
}

type UseCase struct {
	tokens    port.UserTokenSource
	github    port.GitHubUserAPI
	repos     port.RepositoryRepository
	prs       port.PullRequestSnapshotStore
	checks    port.CheckRunRecorder
	users     port.UserRepository
	events    port.EventPublisher
	files     port.ChangedFilesSyncer
	reviews   port.ReviewStore
	analysis  port.AnalysisScheduler
	ciMemory  port.CIMemoryStore
	readiness port.ReadinessRequester
	nowFunc   func() time.Time
}

// Option adds an optional collaborator to the import.
type Option func(*UseCase)

// WithAnalysisScheduler has the import schedule the analysis of the open Dependabot PRs it finds.
func WithAnalysisScheduler(s port.AnalysisScheduler) Option {
	return func(uc *UseCase) { uc.analysis = s }
}

// WithCIMemory has the checks the import reads teach each repository that it runs CI
// (entity.LearnCIPresence), so its next PR waits for CI from the start.
func WithCIMemory(store port.CIMemoryStore) Option {
	return func(uc *UseCase) { uc.ciMemory = store }
}

// WithReadinessRequester has a follow that was saved, and every repository a sync brought in line,
// queue a readiness check. The check runs in the background queue, never on the import's path.
func WithReadinessRequester(r port.ReadinessRequester) Option {
	return func(uc *UseCase) { uc.readiness = r }
}

// NewUseCase wires the import. files (optional) reads each open PR's changed files, so the
// importer's turn is known as soon as the repository shows up; reviews (optional) stores the
// reviews read with them, so approvals already given are not ignored.
func NewUseCase(
	tokens port.UserTokenSource,
	github port.GitHubUserAPI,
	repos port.RepositoryRepository,
	prs port.PullRequestSnapshotStore,
	checks port.CheckRunRecorder,
	users port.UserRepository,
	events port.EventPublisher,
	files port.ChangedFilesSyncer,
	reviews port.ReviewStore,
	opts ...Option,
) *UseCase {
	uc := &UseCase{tokens: tokens, github: github, repos: repos, prs: prs, checks: checks, users: users, events: events, files: files, reviews: reviews, nowFunc: time.Now}
	for _, opt := range opts {
		opt(uc)
	}
	return uc
}

// ListAccounts returns the installations (user and organization accounts) the user can reach.
func (uc *UseCase) ListAccounts(ctx context.Context, userID uint64) ([]entity.Installation, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	token, err := uc.tokens.AccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	return uc.github.ListInstallations(ctx, token)
}

// ListRepositories returns the repositories of one installation that the user can reach,
// flagged with whether the user already follows them.
func (uc *UseCase) ListRepositories(ctx context.Context, userID uint64, installationID int64) ([]ImportableRepository, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	token, err := uc.tokens.AccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	available, err := uc.github.ListInstallationRepositories(ctx, token, installationID)
	if err != nil {
		return nil, err
	}
	followed, err := uc.repos.ListFollowedByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	followedByGitHubID := make(map[int64]uint64, len(followed))
	for _, r := range followed {
		followedByGitHubID[r.GitHubRepoID] = r.ID
	}

	out := make([]ImportableRepository, 0, len(available))
	for _, r := range available {
		repoID, ok := followedByGitHubID[r.GitHubRepoID]
		out = append(out, ImportableRepository{InstallationRepository: r, Followed: ok, RepositoryID: repoID})
	}
	return out, nil
}

// Import follows a repository after confirming, through GitHub, that the user reaches it via
// the given installation. Unknown installations or repositories yield entity.ErrNotFound.
func (uc *UseCase) Import(ctx context.Context, userID uint64, installationID, githubRepoID int64) (*entity.Repository, error) {
	if err := ctx.Err(); err != nil {
		return nil, context.Cause(ctx)
	}
	if installationID <= 0 || githubRepoID <= 0 {
		return nil, entity.ErrInvalidInput
	}
	token, err := uc.tokens.AccessToken(ctx, userID)
	if err != nil {
		return nil, err
	}
	available, err := uc.github.ListInstallationRepositories(ctx, token, installationID)
	if err != nil {
		return nil, err
	}

	var target *entity.InstallationRepository
	for i := range available {
		if available[i].GitHubRepoID == githubRepoID {
			target = &available[i]
			break
		}
	}
	if target == nil {
		return nil, entity.ErrNotFound
	}

	var cachedRules []entity.CodeownerRule
	codeownersStatus := entity.CodeownersUnknown
	if existing, err := uc.repos.GetByGitHubRepoID(ctx, githubRepoID); err == nil {
		cachedRules = existing.CachedCodeownersRules
		codeownersStatus = existing.CodeownersStatus
	} else if !errors.Is(err, entity.ErrNotFound) {
		return nil, err
	}
	if rules, status, ok := uc.loadCodeowners(ctx, token, *target); ok {
		cachedRules, codeownersStatus = rules, status
	}

	repo := target.ToRepository(cachedRules)
	repo.CodeownersStatus = codeownersStatus
	if err := uc.repos.Upsert(ctx, repo); err != nil {
		return nil, err
	}
	// Read the open PRs before recording the follow: a failure leaves the repository unfollowed, so
	// the user can simply import it again (every step converges, ADR-0011).
	if _, err := uc.backfillOpenPullRequests(ctx, token, repo, *target, false); err != nil {
		return nil, err
	}
	if err := uc.repos.SetUserFollow(ctx, userID, repo.ID, true); err != nil {
		return nil, err
	}
	_ = uc.events.Publish(ctx, entity.ActivityEvent{
		ID:             "follow-" + strconv.FormatUint(repo.ID, 10),
		Type:           "repository.followed",
		RepositoryID:   repo.ID,
		RepositoryName: repo.FullName,
		ActorLogin:     uc.actorLogin(ctx, userID),
		OccurredAt:     uc.nowFunc().UTC(),
	})
	uc.requestReadiness(ctx, repo)
	return repo, nil
}

// requestReadiness queues the repository's readiness check. Readiness is secondary: a failure is
// logged and never fails an import or a sync, whose own work already converged (ADR-0011).
func (uc *UseCase) requestReadiness(ctx context.Context, repo *entity.Repository) {
	if uc.readiness == nil || ctx.Err() != nil {
		return
	}
	if err := uc.readiness.RequestReadinessCheck(ctx, repo.ID, ""); err != nil {
		slog.Warn("queueing the readiness check failed", "repository", repo.FullName, "err", err)
	}
}

// backfillStats says what a pass over a repository's open PRs found.
type backfillStats struct {
	added, updated int
	// open holds the numbers of the PRs GitHub listed as open.
	open map[int]bool
}

// backfillOpenPullRequests stores the repository's open PRs and their CI, so they show up without
// waiting for their next webhook. With refresh false (import) a PR that is already stored is kept as
// is: webhooks keep it current, and the older listing must never rewind it. With refresh true
// (resync, the user asked GitHub's current word) a stored PR is brought in line with GitHub, its
// merge state read one PR at a time (the list does not carry it; an import leaves it unknown for the
// workspace load to read). No activity is published per PR.
func (uc *UseCase) backfillOpenPullRequests(ctx context.Context, token string, repo *entity.Repository, target entity.InstallationRepository, refresh bool) (backfillStats, error) {
	stats := backfillStats{open: map[int]bool{}}
	open, err := uc.github.ListOpenPullRequests(ctx, token, target.Owner, target.Name)
	if err != nil {
		return stats, err
	}
	for _, remote := range open {
		if err := ctx.Err(); err != nil {
			return stats, context.Cause(ctx)
		}
		stats.open[remote.Number] = true
		if existing, err := uc.prs.GetByRepoAndNumber(ctx, repo.ID, remote.Number); err == nil {
			if refresh {
				changed, err := uc.refreshPullRequest(ctx, token, repo, target, existing, remote)
				if err != nil {
					return stats, err
				}
				if changed {
					stats.updated++
				}
			}
			if err := uc.syncTurnFacts(ctx, token, repo, target, existing); err != nil {
				return stats, err
			}
			continue
		} else if !errors.Is(err, entity.ErrNotFound) {
			return stats, err
		}
		ci, err := uc.recordCheckRuns(ctx, token, repo, target, remote.HeadSHA)
		if err != nil {
			return stats, err
		}
		if err := ctx.Err(); err != nil {
			return stats, context.Cause(ctx)
		}
		merge := entity.MergeableStateUnknown
		if refresh {
			state, ok, err := uc.liveMergeState(ctx, token, target, remote)
			if err != nil {
				return stats, err
			}
			if ok {
				merge = state
			}
		}
		pr := &entity.PullRequest{
			RepositoryID:   repo.ID,
			RepositoryName: repo.FullName,
			GitHubPRID:     remote.GitHubPRID,
			Number:         remote.Number,
			Title:          remote.Title,
			AuthorLogin:    remote.AuthorLogin,
			HTMLURL:        remote.HTMLURL,
			IsDependabot:   entity.IsDependabotAuthor(remote.AuthorLogin),
			IsDraft:        remote.IsDraft,
			State:          entity.PRStateOpen,
			MergeableState: merge,
			CIStatus:       ci,
			HeadSHA:        remote.HeadSHA,
			BaseRef:        remote.BaseRef,
			UpdatedAt:      uc.nowFunc().UTC(),
		}
		if err := uc.prs.Upsert(ctx, pr); err != nil {
			return stats, err
		}
		stats.added++
		if err := uc.syncTurnFacts(ctx, token, repo, target, pr); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// refreshPullRequest brings a stored PR in line with what GitHub lists now: title, draft flag, base,
// head commit (and the CI of that commit), open again if it was reopened, and the merge state GitHub
// has now for that head (unknown when it cannot say). It writes only when something differs, and
// reports whether it did.
func (uc *UseCase) refreshPullRequest(ctx context.Context, token string, repo *entity.Repository, target entity.InstallationRepository, existing *entity.PullRequest, remote entity.RemotePullRequest) (bool, error) {
	ci, err := uc.recordCheckRuns(ctx, token, repo, target, remote.HeadSHA)
	if err != nil {
		return false, err
	}
	next := *existing
	next.Title, next.IsDraft, next.BaseRef = remote.Title, remote.IsDraft, remote.BaseRef
	next.HeadSHA, next.CIStatus, next.State = remote.HeadSHA, ci, entity.PRStateOpen
	if existing.HeadSHA != remote.HeadSHA || existing.State != entity.PRStateOpen {
		next.MergeableState = entity.MergeableStateUnknown
	}
	state, ok, err := uc.liveMergeState(ctx, token, target, remote)
	if err != nil {
		return false, err
	}
	if ok {
		next.MergeableState = state
	}
	if next.Title == existing.Title && next.IsDraft == existing.IsDraft && next.BaseRef == existing.BaseRef &&
		next.HeadSHA == existing.HeadSHA && next.CIStatus == existing.CIStatus && next.State == existing.State &&
		next.MergeableState == existing.MergeableState {
		return false, nil
	}
	next.UpdatedAt = uc.nowFunc().UTC()
	if err := uc.prs.Upsert(ctx, &next); err != nil {
		return false, err
	}
	*existing = next
	return true, nil
}

// liveMergeState asks GitHub for a listed PR's merge state, which the list does not carry. ok is
// false when GitHub cannot say for the listed head commit (unreadable, closed or pushed since). Only
// a cancellation or a rate limit is an error: one unreadable PR never fails the resync (ADR-0013).
func (uc *UseCase) liveMergeState(ctx context.Context, token string, target entity.InstallationRepository, remote entity.RemotePullRequest) (entity.MergeableState, bool, error) {
	live, err := uc.github.GetPullRequest(ctx, token, target.Owner, target.Name, remote.Number)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, context.Cause(ctx)
		}
		if errors.Is(err, entity.ErrRateLimited) {
			return "", false, err
		}
		return "", false, nil
	}
	if !live.Open || live.HeadSHA != remote.HeadSHA {
		return "", false, nil
	}
	return live.MergeableState, true, nil
}

// syncTurnFacts reads what decides a PR's turn: its changed files and its reviews. Both are only
// read for open, human PRs of a repository with CODEOWNERS: nobody else is ever given a turn.
func (uc *UseCase) syncTurnFacts(ctx context.Context, token string, repo *entity.Repository, target entity.InstallationRepository, pr *entity.PullRequest) error {
	if uc.analysis != nil && pr.IsDependabot && pr.State == entity.PRStateOpen {
		uc.analysis.ScheduleAnalysis(ctx, pr.ID) // in the background; import does not wait for it
	}
	if err := uc.syncChangedFiles(ctx, token, repo, pr); err != nil {
		return err
	}
	return uc.syncReviews(ctx, token, repo, target, pr)
}

// syncReviews stores the reviews GitHub already recorded on a PR; webhooks keep them current
// afterwards. Storing is idempotent, and a dismissed review is never revived.
func (uc *UseCase) syncReviews(ctx context.Context, token string, repo *entity.Repository, target entity.InstallationRepository, pr *entity.PullRequest) error {
	if uc.reviews == nil || pr.IsDependabot || pr.State != entity.PRStateOpen || repo.CodeownersStatus != entity.CodeownersPresent {
		return nil
	}
	reviews, err := uc.github.ListPullRequestReviews(ctx, token, target.Owner, target.Name, pr.Number)
	if err != nil {
		return err
	}
	for _, review := range reviews {
		if err := ctx.Err(); err != nil {
			return context.Cause(ctx)
		}
		review.PullRequestID = pr.ID
		if _, err := uc.reviews.UpsertReview(ctx, review); err != nil {
			return err
		}
	}
	return nil
}

// syncChangedFiles reads the files of an open, human PR when the repository has CODEOWNERS (only
// then can they give someone a turn). Already-stored commits are skipped by the syncer.
func (uc *UseCase) syncChangedFiles(ctx context.Context, token string, repo *entity.Repository, pr *entity.PullRequest) error {
	if uc.files == nil || pr.IsDependabot || pr.State != entity.PRStateOpen || repo.CodeownersStatus != entity.CodeownersPresent {
		return nil
	}
	return uc.files.SyncWithToken(ctx, token, *repo, *pr)
}

// recordCheckRuns reads a commit's check runs and legacy commit statuses from GitHub, keeps those
// not behind what a webhook already reported, and derives the commit's CI from everything known.
func (uc *UseCase) recordCheckRuns(ctx context.Context, token string, repo *entity.Repository, target entity.InstallationRepository, sha string) (entity.CIStatus, error) {
	runs, err := uc.github.ListCommitCheckRuns(ctx, token, target.Owner, target.Name, sha)
	if err != nil {
		return "", err
	}
	for _, run := range runs {
		run.RepositoryID = repo.ID
		stored, err := uc.checks.GetCheckRun(ctx, run.ID)
		switch {
		case err == nil:
			if *stored == run || !run.Supersedes(*stored) {
				continue
			}
		case !errors.Is(err, entity.ErrNotFound):
			return "", err
		}
		if err := uc.checks.UpsertCheckRun(ctx, run); err != nil {
			return "", err
		}
	}
	statuses, err := uc.github.ListCommitStatuses(ctx, token, target.Owner, target.Name, sha)
	if err != nil {
		return "", err
	}
	for _, status := range statuses {
		status.RepositoryID, status.HeadSHA = repo.ID, sha
		stored, err := uc.checks.GetCommitStatus(ctx, status.ID)
		switch {
		case err == nil:
			if *stored == status {
				continue
			}
		case !errors.Is(err, entity.ErrNotFound):
			return "", err
		}
		if err := uc.checks.UpsertCommitStatus(ctx, status); err != nil {
			return "", err
		}
	}
	known, err := uc.checks.ListCheckRuns(ctx, repo.ID, sha)
	if err != nil {
		return "", err
	}
	ci := entity.DeriveCIStatus(known)
	if err := uc.learnCI(ctx, repo, ci); err != nil {
		return "", err
	}
	return ci, nil
}

// learnCI records what an open PR's CI teaches about its repository. It is silent: an import or a
// sync reloads the workspace when it is done, and announcing it would flood the timeline.
func (uc *UseCase) learnCI(ctx context.Context, repo *entity.Repository, ci entity.CIStatus) error {
	presence, learns := entity.LearnCIPresence(ci, false)
	if uc.ciMemory == nil || !learns || presence == repo.CIPresence {
		return nil
	}
	if _, err := uc.ciMemory.RecordCIPresence(ctx, repo.ID, presence); err != nil {
		return err
	}
	repo.CIPresence = presence
	return nil
}

// loadCodeowners reads the repository's CODEOWNERS with the user's token. ok is false when
// GitHub could not answer, so the caller keeps what it knew instead of guessing "absent".
func (uc *UseCase) loadCodeowners(ctx context.Context, token string, repo entity.InstallationRepository) ([]entity.CodeownerRule, entity.CodeownersStatus, bool) {
	for _, path := range service.CodeownersPaths {
		content, err := uc.github.GetRepositoryFile(ctx, token, repo.Owner, repo.Name, path)
		if err == nil {
			return service.ParseCodeowners(string(content)), entity.CodeownersPresent, true
		}
		if !errors.Is(err, entity.ErrNotFound) {
			return nil, entity.CodeownersUnknown, false
		}
	}
	return nil, entity.CodeownersAbsent, true
}

// Unfollow stops the user from following a repository. The repository row stays, since other
// users may follow it.
func (uc *UseCase) Unfollow(ctx context.Context, userID, repositoryID uint64) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	if repositoryID == 0 {
		return entity.ErrInvalidInput
	}
	return uc.repos.SetUserFollow(ctx, userID, repositoryID, false)
}

// actorLogin names who followed, for the "my activity" timeline. An unknown user leaves it empty.
func (uc *UseCase) actorLogin(ctx context.Context, userID uint64) string {
	user, err := uc.users.GetByID(ctx, userID)
	if err != nil {
		return ""
	}
	return user.Login
}
