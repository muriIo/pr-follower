package port

import (
	"context"
	"io"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

type UserRepository interface {
	Upsert(ctx context.Context, user *entity.User) error
	GetByID(ctx context.Context, id uint64) (*entity.User, error)
	GetByGitHubID(ctx context.Context, ghID int64) (*entity.User, error)
}

type SessionRepository interface {
	Create(ctx context.Context, session *entity.Session) error
	GetByTokenHash(ctx context.Context, tokenHash string) (*entity.Session, error)
	Delete(ctx context.Context, tokenHash string) error
	// DeleteExpired removes every session expired at now and reports how many.
	DeleteExpired(ctx context.Context, now time.Time) (int64, error)
}

// OrgMembershipChecker tells, as the GitHub App installed on the organization, whether a GitHub account
// belongs to it, publicly or privately (ADR-0015). login is checked; githubID guards against a stale
// login after the account was renamed. (false, nil) only when GitHub confirmed the account is not a
// member; any error means it could not be told (unavailable, rate limited, app not installed there,
// or missing the organization Members permission).
type OrgMembershipChecker interface {
	IsOrgMember(ctx context.Context, org, login string, githubID int64) (bool, error)
}

// MemberAccessStore finds who can read stored data and takes that access away (ADR-0015).
type MemberAccessStore interface {
	// ListUsersWithAccess returns every user with a session or a followed repository (tokens excluded).
	ListUsersWithAccess(ctx context.Context) ([]entity.User, error)
	// RevokeUserAccess deletes the user's sessions, follows, per-user PR state and sync job in one
	// transaction, and reports what it removed (nothing when it already ran).
	RevokeUserAccess(ctx context.Context, userID uint64) (entity.RevokedAccess, error)
}

// TokenCipher encrypts GitHub tokens at rest (ADR-0010).
type TokenCipher interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}

// GitHubOAuth is the GitHub App user-authorization (web application flow) port (ADR-0010).
type GitHubOAuth interface {
	AuthorizeURL(state, codeChallenge string) string
	ExchangeCode(ctx context.Context, code, codeVerifier string) (entity.OAuthToken, error)
	RefreshToken(ctx context.Context, refreshToken string) (entity.OAuthToken, error)
	FetchProfile(ctx context.Context, accessToken string) (entity.GitHubProfile, error)
}

// UserTokenSource yields a usable GitHub user access token for a signed-in user (ADR-0010).
type UserTokenSource interface {
	AccessToken(ctx context.Context, userID uint64) (string, error)
}

// InstallationTokenSource authenticates as the GitHub App on one installation, for reads that have
// no signed-in user behind them (webhooks, background analysis). entity.ErrNotFound means the app is
// no longer installed there; entity.ErrUnauthorized means GitHub rejected the app's credentials.
type InstallationTokenSource interface {
	InstallationToken(ctx context.Context, installationID int64) (string, error)
}

// GitHubUserAPI reads what a user can reach through the GitHub App, using their user token.
type GitHubUserAPI interface {
	ListInstallations(ctx context.Context, accessToken string) ([]entity.Installation, error)
	ListInstallationRepositories(ctx context.Context, accessToken string, installationID int64) ([]entity.InstallationRepository, error)
	// GetRepositoryFile returns a file's raw content; entity.ErrNotFound when it does not exist.
	GetRepositoryFile(ctx context.Context, accessToken, owner, name, path string) ([]byte, error)
	// ListPullRequestFiles lists a PR's changed files; entity.ErrNotFound for an unknown PR.
	ListPullRequestFiles(ctx context.Context, accessToken, owner, name string, number int) ([]entity.ChangedFile, error)
	// ListOpenPullRequests lists a repository's open PRs; entity.ErrNotFound for an unknown repository.
	ListOpenPullRequests(ctx context.Context, accessToken, owner, name string) ([]entity.RemotePullRequest, error)
	// ListCommitCheckRuns lists the CI check runs GitHub reported for a commit (none when there is no CI).
	ListCommitCheckRuns(ctx context.Context, accessToken, owner, name, sha string) ([]entity.CheckRun, error)
	// GetPullRequest reads a PR's live state (open, merged, closed); entity.ErrNotFound when it is gone.
	GetPullRequest(ctx context.Context, accessToken, owner, name string, number int) (entity.RemotePullRequestState, error)
	// ListCommitStatuses lists a commit's legacy statuses, the latest per context (Jenkins, Vercel).
	ListCommitStatuses(ctx context.Context, accessToken, owner, name, sha string) ([]entity.CommitStatus, error)
	// ListPullRequestReviews lists the reviews recorded on a PR (drafts excluded).
	ListPullRequestReviews(ctx context.Context, accessToken, owner, name string, number int) ([]entity.PullRequestReview, error)
}

// PullRequestSnapshotStore stores the PRs read from GitHub when a repository is imported.
type PullRequestSnapshotStore interface {
	GetByRepoAndNumber(ctx context.Context, repoID uint64, number int) (*entity.PullRequest, error)
	Upsert(ctx context.Context, pr *entity.PullRequest) error
	ListOpenByRepoIDs(ctx context.Context, repoIDs []uint64) ([]entity.PullRequest, error)
}

// CommitStatusStore keeps legacy commit statuses (Jenkins, Vercel), by GitHub's status id. Reading
// a commit's checks (ListCheckRuns) returns its statuses too, shaped like checks.
type CommitStatusStore interface {
	UpsertCommitStatus(ctx context.Context, status entity.CommitStatus) error
	GetCommitStatus(ctx context.Context, id int64) (*entity.CommitStatus, error)
}

// CheckRunRecorder keeps the check runs read at import so later check_run webhooks converge.
type CheckRunRecorder interface {
	CommitStatusStore
	UpsertCheckRun(ctx context.Context, run entity.CheckRun) error
	GetCheckRun(ctx context.Context, id int64) (*entity.CheckRun, error)
	ListCheckRuns(ctx context.Context, repositoryID uint64, headSHA string) ([]entity.CheckRun, error)
}

// RepositoryAccessStore updates repository access from installation webhooks (ADR-0010).
type RepositoryAccessStore interface {
	GetByGitHubRepoID(ctx context.Context, ghRepoID int64) (*entity.Repository, error)
	ListByInstallation(ctx context.Context, installationID int64) ([]entity.Repository, error)
	SaveAccess(ctx context.Context, repo *entity.Repository) error
}

// FollowChecker scopes live events to the repositories a user follows.
type FollowChecker interface {
	IsFollowing(ctx context.Context, userID, repositoryID uint64) (bool, error)
}

// CheckRunStore keeps CI check runs and finds the PRs a commit belongs to.
type CheckRunStore interface {
	CommitStatusStore
	UpsertCheckRun(ctx context.Context, run entity.CheckRun) error
	GetCheckRun(ctx context.Context, id int64) (*entity.CheckRun, error)
	ListCheckRuns(ctx context.Context, repositoryID uint64, headSHA string) ([]entity.CheckRun, error)
	ListOpenByHeadSHA(ctx context.Context, repositoryID uint64, headSHA string) ([]entity.PullRequest, error)
}

// CIMemoryStore keeps what each repository's PRs taught about its CI (entity.CIPresence).
type CIMemoryStore interface {
	// RecordCIPresence stores the repository's CI presence and reports whether it changed: a
	// redelivery, or a replica that learned the same thing first, changes nothing (ADR-0011, ADR-0012).
	RecordCIPresence(ctx context.Context, repositoryID uint64, presence entity.CIPresence) (bool, error)
}

// FollowedRepositories lists the repositories a user follows.
type FollowedRepositories interface {
	ListFollowedByUser(ctx context.Context, userID uint64) ([]entity.Repository, error)
}

// PullRequestHeads tells the stored head commit of a PR, when PR Follower knows it.
type PullRequestHeads interface {
	HeadSHA(ctx context.Context, repositoryID uint64, number int) (string, bool)
}

type RepositoryRepository interface {
	Upsert(ctx context.Context, repo *entity.Repository) error
	GetByID(ctx context.Context, id uint64) (*entity.Repository, error)
	GetByGitHubRepoID(ctx context.Context, ghRepoID int64) (*entity.Repository, error)
	ListFollowedByUser(ctx context.Context, userID uint64) ([]entity.Repository, error)
	SetUserFollow(ctx context.Context, userID, repoID uint64, follow bool) error
}

type PullRequestRepository interface {
	Upsert(ctx context.Context, pr *entity.PullRequest) error
	GetByID(ctx context.Context, id uint64) (*entity.PullRequest, error)
	GetByRepoAndNumber(ctx context.Context, repoID uint64, number int) (*entity.PullRequest, error)
	ListOpenByRepoIDs(ctx context.Context, repoIDs []uint64) ([]entity.PullRequest, error)
	SaveAnalysis(ctx context.Context, analysis *entity.DependabotAnalysis) error
	GetAnalysisByPRAndSHA(ctx context.Context, prID uint64, headSHA string) (*entity.DependabotAnalysis, error)
	UpsertUserPRState(ctx context.Context, state *entity.UserPRState) error
	GetUserPRState(ctx context.Context, prID, userID uint64) (*entity.UserPRState, error)
	ListUserPRStates(ctx context.Context, userID uint64, prIDs []uint64) (map[uint64]entity.UserPRState, error)
}

type GitHubGateway interface {
	GetFileContent(ctx context.Context, repo entity.Repository, ref, filePath string) ([]byte, error)
	ListPRChangedFiles(ctx context.Context, repo entity.Repository, prNumber int) ([]entity.ChangedFile, error)
	StreamRepoTarball(ctx context.Context, repo entity.Repository, ref string) (io.ReadCloser, error)
	// The writes act as the user whose accessToken is given (never as the app). An outcome GitHub
	// did not answer for is entity.ErrOutcomeUnknown; a refusal is ErrForbidden, ErrNotFound or
	// ErrConflict with GitHub's explanation.
	// ApprovePullRequest returns the review GitHub recorded.
	ApprovePullRequest(ctx context.Context, accessToken string, repo entity.Repository, prNumber int, body string) (entity.PullRequestReview, error)
	MergePullRequest(ctx context.Context, accessToken string, repo entity.Repository, prNumber int, method string) error
	CreatePRComment(ctx context.Context, accessToken string, repo entity.Repository, prNumber int, comment string) error
}

// PullRequestStateReader reads a PR's live state and reviews with a user's token, so an action
// can check what GitHub says now (and confirm an ambiguous outcome) before and after writing.
type PullRequestStateReader interface {
	GetPullRequest(ctx context.Context, accessToken, owner, name string, number int) (entity.RemotePullRequestState, error)
	ListPullRequestReviews(ctx context.Context, accessToken, owner, name string, number int) ([]entity.PullRequestReview, error)
	// ListCommitCheckRuns and ListCommitStatuses read what GitHub shows as a commit's checks right now.
	ListCommitCheckRuns(ctx context.Context, accessToken, owner, name, sha string) ([]entity.CheckRun, error)
	ListCommitStatuses(ctx context.Context, accessToken, owner, name, sha string) ([]entity.CommitStatus, error)
}

type DependencyAnalysisInput struct {
	PullRequest  entity.PullRequest
	Repository   entity.Repository
	PackageName  string
	FromVersion  string
	ToVersion    string
	PackageJSON  []byte
	LockfileName string
	LockfileRaw  []byte
	Advisories   []entity.AdvisoryAndNote
}

type DependencyAnalyzer interface {
	Ecosystem() string
	CanAnalyze(lockfileName string) bool
	AnalyzeLockfile(ctx context.Context, input DependencyAnalysisInput) (*entity.DependabotAnalysis, error)
}

type BlastRadiusScanner interface {
	ScanTarball(ctx context.Context, tarballStream io.Reader, targetPackages []string) ([]entity.BlastRadiusUsage, error)
}

type EventPublisher interface {
	Publish(ctx context.Context, event entity.ActivityEvent) error
}

// LoggedActivity is an activity event with its position in the log. Positions only grow; every
// replica reads the log in this order.
type LoggedActivity struct {
	Seq   int64
	Event entity.ActivityEvent
}

// ActivityLog is the durable, shared record of activity (the timeline and the live stream's source).
// It is the only state replicas share about activity: whichever replica appends, every replica reads.
type ActivityLog interface {
	// Append records the event and returns its position.
	Append(ctx context.Context, event entity.ActivityEvent) (int64, error)
	// ListSince returns up to limit events with a position after afterSeq, oldest first.
	ListSince(ctx context.Context, afterSeq int64, limit int) ([]LoggedActivity, error)
	// LatestSeq is the position of the newest event, 0 when the log is empty.
	LatestSeq(ctx context.Context) (int64, error)
	// Recent returns the newest events of the given repositories, newest first (none for no repositories).
	Recent(ctx context.Context, repositoryIDs []uint64, limit int) ([]entity.ActivityEvent, error)
	// Prune deletes events that occurred before the given time and reports how many.
	Prune(ctx context.Context, before time.Time) (int64, error)
}

// ActivitySignal wakes every replica when something was appended to the ActivityLog. A wake-up carries
// no data (readers go to the log) and may be coalesced or lost; readers must also poll.
type ActivitySignal interface {
	// Notify tells every replica, this one included, that the log has news.
	Notify(ctx context.Context) error
	// Listen returns a channel that receives a value whenever the log may have news, and once after
	// every (re)connection so nothing appended while disconnected is missed. It closes with ctx.
	Listen(ctx context.Context) <-chan struct{}
}

// PullRequestVersionStore keeps, per PR, the newest GitHub updated_at applied from a webhook, so a
// delivery that arrives out of order is recognised as older (ADR-0011). The check and the write are
// one atomic step, whichever replica handles the delivery (ADR-0012).
type PullRequestVersionStore interface {
	// AdvancePullRequestVersion records updatedAt unless a newer version is stored, and reports
	// whether it did (the same version again counts as applied).
	AdvancePullRequestVersion(ctx context.Context, prID uint64, updatedAt time.Time) (bool, error)
}

// AnalysisFailureStore keeps why the latest analysis of a Dependabot PR's commit failed (one row per
// PR and commit, replaced by a newer failure of the same commit).
type AnalysisFailureStore interface {
	RecordAnalysisFailure(ctx context.Context, failure entity.AnalysisFailure) error
	// GetAnalysisFailure is entity.ErrNotFound when the commit's analysis never failed.
	GetAnalysisFailure(ctx context.Context, prID uint64, headSHA string) (*entity.AnalysisFailure, error)
}

// SyncJobStore keeps each user's latest sync where every API replica sees it (one row per user).
type SyncJobStore interface {
	// ClaimSyncJob starts run runID for the user, unless a run is going whose heartbeat is not older
	// than staleBefore; it reports whether the claim was made. It is atomic across replicas.
	ClaimSyncJob(ctx context.Context, userID uint64, runID string, now, staleBefore time.Time) (bool, error)
	// GetSyncJob returns the user's latest sync, or entity.ErrNotFound when they never ran one.
	GetSyncJob(ctx context.Context, userID uint64) (entity.SyncJob, error)
	// HeartbeatSyncJob records the run's progress and that it is alive, and reports whether a cancel
	// was asked. It is entity.ErrNotFound when the run is no longer the user's running one.
	HeartbeatSyncJob(ctx context.Context, userID uint64, runID string, progress entity.SyncProgress, now time.Time) (cancelRequested bool, err error)
	// FinishSyncJob records how run job.RunID ended; it changes nothing when another run took over.
	FinishSyncJob(ctx context.Context, job entity.SyncJob) error
	// RequestSyncJobCancel asks the user's running sync (heartbeat not older than staleBefore) to
	// stop, and reports whether there was one.
	RequestSyncJobCancel(ctx context.Context, userID uint64, staleBefore time.Time) (bool, error)
}

// ReplicaBroadcast delivers short messages to every API replica, this one included. Delivery is at most
// once: a replica that is disconnected when a message is sent never sees it.
type ReplicaBroadcast interface {
	// Broadcast sends message to every replica.
	Broadcast(ctx context.Context, message string) error
	// Subscribe returns a channel receiving every message broadcast from now on. It closes with ctx.
	Subscribe(ctx context.Context) <-chan string
}

// ChangedFilesStore keeps the files each PR changes at its head commit (one row per PR).
type ChangedFilesStore interface {
	SaveChangedFiles(ctx context.Context, files entity.PRChangedFiles) error
	ListChangedFiles(ctx context.Context, prIDs []uint64) (map[uint64]entity.PRChangedFiles, error)
}

// ReviewStore keeps the reviews GitHub recorded, by GitHub's review id.
type ReviewStore interface {
	// UpsertReview stores a review and reports whether anything changed (false on a redelivery).
	UpsertReview(ctx context.Context, review entity.PullRequestReview) (bool, error)
	ListReviews(ctx context.Context, prIDs []uint64) (map[uint64][]entity.PullRequestReview, error)
}

// CheckRunBatchReader reads the check runs of many commits in one query: every run whose repository
// and commit are both among those given (callers group the result by repository and commit).
type CheckRunBatchReader interface {
	ListCheckRunsForCommits(ctx context.Context, repositoryIDs []uint64, headSHAs []string) ([]entity.CheckRun, error)
}

// RepositoryFollowers lists who follows a repository.
type RepositoryFollowers interface {
	ListFollowerIDs(ctx context.Context, repositoryID uint64) ([]uint64, error)
}

// ReviewThreadsReader reads a PR's review threads from GitHub with a user token; entity.ErrNotFound
// for a PR the token cannot see.
type ReviewThreadsReader interface {
	ListReviewThreads(ctx context.Context, accessToken, owner, name string, number int) (entity.ReviewThreadList, error)
}

// PullRequestFilesReader reads a PR's changed files from GitHub with a user token.
type PullRequestFilesReader interface {
	ListPullRequestFiles(ctx context.Context, accessToken, owner, name string, number int) ([]entity.ChangedFile, error)
}

// ChangedFilesSyncer makes sure a PR's changed files are stored for its current head commit.
type ChangedFilesSyncer interface {
	// SyncWithToken reads them with the given user token.
	SyncWithToken(ctx context.Context, accessToken string, repo entity.Repository, pr entity.PullRequest) error
	// SyncAsUser reads them with that user's token.
	SyncAsUser(ctx context.Context, userID uint64, repo entity.Repository, pr entity.PullRequest) error
	// SyncAsFollower reads them with the token of any user who follows the repository.
	SyncAsFollower(ctx context.Context, repo entity.Repository, pr entity.PullRequest) error
}

// PullRequestAnalyzer analyses a Dependabot PR at its head commit and stores the result.
type PullRequestAnalyzer interface {
	AnalyzePR(ctx context.Context, prID uint64) (*entity.DependabotAnalysis, error)
}

// AnalysisScheduler asks for a PR to be analysed in the background. It never blocks and never
// fails the caller: the work is best effort and can always be asked for again.
type AnalysisScheduler interface {
	ScheduleAnalysis(ctx context.Context, prID uint64)
}

// RepositoryFileReader reads a file from a repository's default branch with the given token (a
// user's, or an installation's): entity.ErrNotFound when it does not exist.
type RepositoryFileReader interface {
	GetRepositoryFile(ctx context.Context, accessToken, owner, name, path string) ([]byte, error)
}

// RepositoryTreeReader lists a repository's file paths at a ref in one recursive call (readiness).
// When GitHub truncates the listing it falls back to entity.ReadinessFallbackDirs and reports
// Truncated. entity.ErrNotFound for an unknown repository or ref; errors wrap an entity.Err* kind.
type RepositoryTreeReader interface {
	ReadTree(ctx context.Context, accessToken, owner, name, ref string) (entity.RepositoryTree, error)
}

// BranchProtectionReader tells whether a branch requires pull requests: classic protection (the
// branch's `protected` flag) or an active ruleset with a pull_request rule. A refusal to tell
// (403 for a missing permission) is not an error: it returns Known false.
type BranchProtectionReader interface {
	ReadBranchProtection(ctx context.Context, accessToken, owner, name, branch string) (entity.BranchProtection, error)
}

// ReadinessStore keeps the readiness checklist: item states, the team's dismissals and the check
// queue, where every replica sees them (ADR-0012). Writes are idempotent (ADR-0011).
type ReadinessStore interface {
	// SaveReadinessItems upserts a repository's item states and returns those whose state changed
	// (an item stored for the first time is a change with From ""). Nothing changed, nothing returned.
	SaveReadinessItems(ctx context.Context, repositoryID uint64, items []entity.ReadinessItem) ([]entity.ReadinessChange, error)
	// ListReadinessItems returns the stored items of the given repositories, keyed by repository id.
	ListReadinessItems(ctx context.Context, repositoryIDs []uint64) (map[uint64][]entity.ReadinessItem, error)

	// DismissReadinessItem records the dismissal and reports whether it was new (false when the item
	// was already dismissed: the first dismissal is kept).
	DismissReadinessItem(ctx context.Context, dismissal entity.ReadinessDismissal) (bool, error)
	// RestoreReadinessItem removes a dismissal and reports whether there was one.
	RestoreReadinessItem(ctx context.Context, repositoryID uint64, key entity.ReadinessItemKey) (bool, error)
	// ListReadinessDismissals returns the dismissals of the given repositories, keyed by repository id.
	ListReadinessDismissals(ctx context.Context, repositoryIDs []uint64) (map[uint64][]entity.ReadinessDismissal, error)

	// EnqueueReadinessCheck makes the repository's check pending (creating its row) and records
	// triggerLogin, and reports whether its status changed. A check already pending stays pending
	// (its trigger is replaced by a non-empty one); a check being run is left alone unless its claim
	// is older than staleBefore.
	EnqueueReadinessCheck(ctx context.Context, repositoryID uint64, triggerLogin string, staleBefore time.Time) (bool, error)
	// EnqueueMissingReadinessChecks creates a pending row for each given repository that has none and
	// returns the ids it queued (none when every one already has a row).
	EnqueueMissingReadinessChecks(ctx context.Context, repositoryIDs []uint64) ([]uint64, error)
	// ClaimReadinessChecks atomically moves up to limit pending checks (and checking ones claimed
	// before staleBefore) to checking, claimed at now with one more attempt, and returns them. Two
	// replicas never claim the same check.
	ClaimReadinessChecks(ctx context.Context, limit int, now, staleBefore time.Time) ([]entity.ReadinessCheck, error)
	// FinishReadinessCheck records how a claimed check ended (Status done or failed, CheckedSHA,
	// ProtectionCheckedAt, ErrorCode, FinishedAt), or hands an unfinished claim back to the queue
	// (Status pending: a rate limit stopped the batch). It changes nothing unless the check is still
	// checking with that claim (claimedAt): a check re-queued or re-claimed meanwhile wins.
	FinishReadinessCheck(ctx context.Context, check entity.ReadinessCheck, claimedAt time.Time) (bool, error)
	// ListReadinessChecks returns the queue rows of the given repositories, keyed by repository id
	// (a repository without a row is absent).
	ListReadinessChecks(ctx context.Context, repositoryIDs []uint64) (map[uint64]entity.ReadinessCheck, error)
}

// ReviewActivityReader summarises stored reviews per repository since a time (the review_bot item).
type ReviewActivityReader interface {
	// ReviewActivitySince returns, per given repository, whether any review and any bot review
	// (entity.PullRequestReview.IsBot) were submitted on its PRs at or after since. Repositories
	// without reviews are present with a zero ReviewActivity.
	ReviewActivitySince(ctx context.Context, repositoryIDs []uint64, since time.Time) (map[uint64]entity.ReviewActivity, error)
}

// ReadinessRequester asks for readiness checks; the hooks (import, push, sync, workspace load)
// depend on it. It never blocks on the check itself: checks run in the background queue.
type ReadinessRequester interface {
	// RequestReadinessCheck queues a check of the repository, crediting triggerLogin ("" for none).
	RequestReadinessCheck(ctx context.Context, repositoryID uint64, triggerLogin string) error
	// EnsureReadinessChecks queues a first check for every given repository that never had one,
	// and starts working through the queue when anything is pending.
	EnsureReadinessChecks(ctx context.Context, repositoryIDs []uint64) error
}

// ReadinessSummaryReader gives the workspace snapshot each repository's ring: counts over the
// stored items (the review_bot item evaluated fresh from stored reviews), minus dismissals, and
// the check status. A repository never checked yet is absent.
type ReadinessSummaryReader interface {
	ReadinessSummaries(ctx context.Context, repositoryIDs []uint64) (map[uint64]entity.ReadinessSummary, error)
}

// CodeownersRefresher re-reads a repository's CODEOWNERS and updates the cached rules.
type CodeownersRefresher interface {
	RefreshCodeowners(ctx context.Context, repo entity.Repository) error
}

// WorkspaceSyncer brings a user's followed repositories in line with GitHub, telling report where it
// is before each repository and when it is done.
type WorkspaceSyncer interface {
	ResyncReporting(ctx context.Context, userID uint64, report func(entity.SyncProgress)) (entity.SyncResult, error)
}

// NotificationStore keeps notifications and each user's notification settings (ADR-0017).
type NotificationStore interface {
	// CreateNotifications stores the notifications not stored yet (by user and Key) and returns
	// only those, with their ids: a second call with the same ones returns none.
	CreateNotifications(ctx context.Context, notifications []entity.Notification) ([]entity.Notification, error)
	// ListNotifications returns up to limit of a user's notifications older than beforeID (0: the
	// newest), newest first.
	ListNotifications(ctx context.Context, userID, beforeID uint64, limit int) ([]entity.Notification, error)
	// ListNotificationsSince returns up to limit notifications of any user after afterID, oldest first.
	ListNotificationsSince(ctx context.Context, afterID uint64, limit int) ([]entity.Notification, error)
	// LatestNotificationID is the id of the newest notification, 0 when there is none.
	LatestNotificationID(ctx context.Context) (uint64, error)
	CountUnreadNotifications(ctx context.Context, userID uint64) (int, error)
	// MarkNotificationsRead marks the given notifications of the user read, or all of them when ids
	// is empty, and reports how many changed.
	MarkNotificationsRead(ctx context.Context, userID uint64, ids []uint64, at time.Time) (int64, error)
	// PruneNotifications deletes notifications created before the given time.
	PruneNotifications(ctx context.Context, before time.Time) (int64, error)
	// GetNotificationSettings returns the user's settings, the defaults when they never saved any.
	GetNotificationSettings(ctx context.Context, userID uint64) (entity.NotificationSettings, error)
	SaveNotificationSettings(ctx context.Context, userID uint64, settings entity.NotificationSettings, at time.Time) error
}

// Follow is one user following one repository.
type Follow struct {
	UserID       uint64
	RepositoryID uint64
}

// NotifierMemory is what the notifier remembers between activities: what it last saw of each PR for
// each user, which follows it has seen, and how far it has read the activity log.
type NotifierMemory interface {
	// GetNotificationWatch returns nil when the notifier never saw the PR for the user.
	GetNotificationWatch(ctx context.Context, userID, prID uint64) (*entity.NotificationWatch, error)
	SaveNotificationWatch(ctx context.Context, watch entity.NotificationWatch) error
	HasNotificationBaseline(ctx context.Context, userID, repositoryID uint64) (bool, error)
	SaveNotificationBaseline(ctx context.Context, userID, repositoryID uint64, at time.Time) error
	// ListFollowsWithoutBaseline returns up to limit follows the notifier has not seen yet.
	ListFollowsWithoutBaseline(ctx context.Context, limit int) ([]Follow, error)
	// ForgetUnfollowed drops what the notifier saw of repositories nobody follows any more for that user.
	ForgetUnfollowed(ctx context.Context) error
	// LogPosition returns how far the named reader has read, false when it never saved a position.
	LogPosition(ctx context.Context, name string) (int64, bool, error)
	SaveLogPosition(ctx context.Context, name string, seq int64) error
}

// NotificationChannel delivers notifications outside the API: the open panel, Web Push, an app
// (ADR-0017). It only delivers: what a notification is and whether it pops up is decided before.
type NotificationChannel interface {
	Name() string
	Deliver(ctx context.Context, notifications []entity.Notification) error
}

// SingleRunner runs work on one replica at a time across the deployment (a Postgres advisory lock).
type SingleRunner interface {
	// TryRun runs fn and returns true when no other replica holds the named lock; otherwise it returns
	// false without running fn. The lock is released when fn returns.
	TryRun(ctx context.Context, lockID int64, fn func(ctx context.Context) error) (bool, error)
}

// BriefModel is the operator's AI provider, the only way company code leaves the deployment
// (ADR-0018). Every failure wraps an entity.ErrBrief* kind.
type BriefModel interface {
	// Brief sends the prompt (built only by service.BuildBriefPrompt) and returns the raw answer.
	Brief(ctx context.Context, prompt entity.BriefPrompt) (entity.BriefText, error)
	// Probe proves, without spending model tokens, that the provider answers, accepts the key and
	// serves the model: nil, or entity.ErrBriefKeyRefused, ErrBriefModelNotFound or
	// ErrBriefProviderUnavailable.
	Probe(ctx context.Context) error
}

// BriefStatusStore keeps the provider status per configuration fingerprint, shared by every
// replica (ADR-0012).
type BriefStatusStore interface {
	// GetBriefStatus is entity.ErrNotFound when the configuration was never recorded.
	GetBriefStatus(ctx context.Context, fingerprint string) (entity.BriefProviderStatus, error)
	// SaveBriefStatus records the status (and releases a probe claim) and reports whether its state
	// or problems changed: a replica saving what another already saved changes nothing (ADR-0011).
	SaveBriefStatus(ctx context.Context, status entity.BriefProviderStatus) (bool, error)
	// ClaimBriefProbe lets one replica probe: it creates the row when missing (as status) and claims
	// it when next_check_at is not after now and no claim newer than staleBefore holds it.
	ClaimBriefProbe(ctx context.Context, status entity.BriefProviderStatus, replica string, now, staleBefore time.Time) (bool, error)
}

// BriefStore keeps briefs, their usage and the repositories that turned them off (ADR-0012).
type BriefStore interface {
	// GetBrief is entity.ErrNotFound when no brief has the key.
	GetBrief(ctx context.Context, key entity.BriefKey) (entity.Brief, error)
	// LatestBrief is the newest brief of the PR for those owned files and locale, any head;
	// entity.ErrNotFound when there is none.
	LatestBrief(ctx context.Context, prID uint64, ownedFilesHash, locale string) (entity.Brief, error)
	// ClaimBrief starts run b.RunID on b's key (status generating) when no row holds it, the row
	// failed, its claim is older than staleBefore, or replace is true and the row is ready. It
	// reports whether the claim was made; a live claim or a ready brief (without replace) wins.
	ClaimBrief(ctx context.Context, b entity.Brief, replace bool, staleBefore time.Time) (bool, error)
	// FinishBrief stores how run b.RunID ended (ready or failed) and reports whether the run still
	// held the claim.
	FinishBrief(ctx context.Context, b entity.Brief) (bool, error)
	// RestoreBrief ends run runID by putting back the ready brief it was replacing, and reports
	// whether there was one; another run's row is left alone.
	RestoreBrief(ctx context.Context, key entity.BriefKey, runID string) (bool, error)
	// ReleaseBrief ends run runID without a brief (a cancel): the one it was replacing is restored,
	// otherwise the row goes. It reports whether the run still held the claim; another run's row is
	// left alone.
	ReleaseBrief(ctx context.Context, key entity.BriefKey, runID string) (bool, error)
	// RecordBriefUsage counts a finished generation once per run id.
	RecordBriefUsage(ctx context.Context, userID uint64, runID string, at time.Time) error
	// CountBriefUsage is how many generations the user finished at or after since.
	CountBriefUsage(ctx context.Context, userID uint64, since time.Time) (int, error)
	// GetBriefOptout is entity.ErrNotFound when the repository's briefs are on.
	GetBriefOptout(ctx context.Context, repositoryID uint64) (entity.BriefOptout, error)
	// DisableBriefs records the opt-out and reports whether it was new (the first one is kept).
	DisableBriefs(ctx context.Context, optout entity.BriefOptout, userID uint64) (bool, error)
	// EnableBriefs removes the opt-out and reports whether there was one.
	EnableBriefs(ctx context.Context, repositoryID uint64) (bool, error)
}

// PullRequestConversationReader reads, with a user token, what a brief needs of a PR live: its
// description, conversation comments, reviews and review threads with replies (never stored).
type PullRequestConversationReader interface {
	ReadPullRequestConversation(ctx context.Context, accessToken, owner, name string, number int) (entity.PullRequestConversation, error)
}

// RepositoryFileAtRefReader reads a file at a branch or commit; entity.ErrNotFound when it does not exist.
type RepositoryFileAtRefReader interface {
	GetRepositoryFileAt(ctx context.Context, accessToken, owner, name, path, ref string) ([]byte, error)
}

// UserReader reads a stored user.
type UserReader interface {
	GetByID(ctx context.Context, id uint64) (*entity.User, error)
}

// PullRequestFinder finds a stored PR by repository and number; entity.ErrNotFound when unknown.
type PullRequestFinder interface {
	GetByRepoAndNumber(ctx context.Context, repoID uint64, number int) (*entity.PullRequest, error)
}

// ChangedFilesLister reads the stored changed files of PRs (see ChangedFilesStore).
type ChangedFilesLister interface {
	ListChangedFiles(ctx context.Context, prIDs []uint64) (map[uint64]entity.PRChangedFiles, error)
}

// ReviewLister reads the stored reviews of PRs (see ReviewStore).
type ReviewLister interface {
	ListReviews(ctx context.Context, prIDs []uint64) (map[uint64][]entity.PullRequestReview, error)
}

// ReadinessItemsReader reads the stored readiness items (see ReadinessStore).
type ReadinessItemsReader interface {
	ListReadinessItems(ctx context.Context, repositoryIDs []uint64) (map[uint64][]entity.ReadinessItem, error)
}
