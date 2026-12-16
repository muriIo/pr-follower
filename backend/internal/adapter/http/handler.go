package httpadapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/murilo/pr-follower/backend/internal/adapter/github"
	"github.com/murilo/pr-follower/backend/internal/adapter/http/operation"
	"github.com/murilo/pr-follower/backend/internal/adapter/sse"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/usecase/action"
	"github.com/murilo/pr-follower/backend/internal/usecase/auth"
	"github.com/murilo/pr-follower/backend/internal/usecase/botfindings"
	"github.com/murilo/pr-follower/backend/internal/usecase/brief"
	"github.com/murilo/pr-follower/backend/internal/usecase/dependabot"
	"github.com/murilo/pr-follower/backend/internal/usecase/notify"
	"github.com/murilo/pr-follower/backend/internal/usecase/prfiles"
	"github.com/murilo/pr-follower/backend/internal/usecase/readiness"
	"github.com/murilo/pr-follower/backend/internal/usecase/repoimport"
	"github.com/murilo/pr-follower/backend/internal/usecase/syncjob"
	"github.com/murilo/pr-follower/backend/internal/usecase/triage"
	"github.com/murilo/pr-follower/backend/internal/usecase/webhook"
)

const StatusClientClosedRequest = 499

type HandlerDeps struct {
	UserRepo      port.UserRepository
	RepoRepo      port.RepositoryRepository
	PRRepo        port.PullRequestRepository
	TriageUC      *triage.UseCase
	ActionUC      *action.UseCase
	AnalyzeUC     *dependabot.AnalyzeUseCase
	WebhookUC     *webhook.IngestUseCase
	ReviewUC      *webhook.ReviewIngestUseCase
	SyncJobs      *syncjob.Manager
	PushUC        *webhook.PushIngestUseCase
	SSEHub        *sse.Hub
	OpRegistry    *operation.Registry
	WebhookSecret string
	AuthUC        *auth.UseCase
	SecureCookies bool
	ImportUC      *repoimport.UseCase
	InstallURL    string
	// InstallationUC syncs repository access from installation webhooks (ADR-0010).
	InstallationUC *webhook.InstallationUseCase
	// Follows scopes the live event stream to followed repositories. Nil sends nothing.
	Follows port.FollowChecker
	// FilesUC serves the drawer's changed-files preview.
	FilesUC *prfiles.UseCase
	// BotFindingsUC serves the drawer's review-bot findings (docs/implementation-plan.md §7). Nil means
	// the operator switched them off (BOT_REVIEWS_ENABLED=false): the panel hides the section.
	BotFindingsUC *botfindings.UseCase
	// Database answers the API health check (GET /api/v1/healthz). Nil reports unavailable.
	Database DatabasePinger
	// Notifications serves the notification center (ADR-0017). Nil answers 503.
	Notifications *notify.Center
	// ReadinessUC serves a repository's readiness checklist (docs/implementation-plan.md §6). Nil
	// answers 503.
	ReadinessUC *readiness.UseCase
	// BriefUC serves "Brief me" (docs/implementation-plan.md §8). Nil (no GitHub sign-in) answers 503;
	// briefs the operator left off are answered by the use case itself.
	BriefUC *brief.UseCase
}

// DatabasePinger is what the API health check needs from the database (*sql.DB satisfies it).
type DatabasePinger interface {
	PingContext(ctx context.Context) error
}

// apiHealthTimeout bounds the database ping, so a hung database answers 503 rather than leaving
// a load balancer or uptime check waiting.
const apiHealthTimeout = 2 * time.Second

type Handler struct {
	deps HandlerDeps
}

func NewHandler(deps HandlerDeps) *Handler {
	if deps.OpRegistry == nil {
		deps.OpRegistry = operation.NewRegistry()
	}
	return &Handler{deps: deps}
}

// Healthz is the liveness check: the process is up. It never touches the database, so a database
// outage does not get every replica restarted.
func (h *Handler) Healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// APIHealthz is the readiness and external check: the API answers and reaches its database. It is
// public and says nothing about why it is unavailable.
func (h *Handler) APIHealthz(w http.ResponseWriter, r *http.Request) {
	if h.deps.Database == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiHealthTimeout)
	defer cancel()
	if err := h.deps.Database.PingContext(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// ServeSSE streams live activity, scoped to the repositories the signed-in user follows, and that
// user's own notifications (ADR-0017):
// with open GitHub sign-in, no user may see another account's repository or PR activity.
func (h *Handler) ServeSSE(w http.ResponseWriter, r *http.Request) {
	userID := currentUserID(r)
	h.deps.SSEHub.StreamFor(w, r, userID, func(ctx context.Context, ev entity.ActivityEvent) bool {
		if ev.Type == entity.EventBriefStatusChanged {
			return true // the deployment's provider state, no repository data: everyone signed in
		}
		if h.deps.Follows == nil || ev.RepositoryID == 0 {
			return false
		}
		ok, err := h.deps.Follows.IsFollowing(ctx, userID, ev.RepositoryID)
		return err == nil && ok
	})
}

// timelineLimit caps the activity sent with the workspace.
const timelineLimit = 200

// followedTimeline returns recent activity of the repositories the user follows, newest first.
// Like the live stream, nobody sees another account's repositories (events without one go to nobody).
func (h *Handler) followedTimeline(ctx context.Context, userID uint64) ([]entity.ActivityEvent, error) {
	followed, err := h.deps.RepoRepo.ListFollowedByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	ids := make([]uint64, 0, len(followed))
	for _, r := range followed {
		ids = append(ids, r.ID)
	}
	return h.deps.SSEHub.Recent(ctx, ids, timelineLimit)
}

func (h *Handler) GetWorkspace(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	userID := currentUserID(r)
	snapshot, err := h.deps.TriageUC.GetWorkspaceSnapshot(ctx, userID)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	timeline, err := h.followedTimeline(ctx, userID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"snapshot": snapshot,
		"timeline": timeline,
	})
}

func (h *Handler) ApprovePR(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		Body                string `json:"body"`
		WithoutWaitingForCI bool   `json:"without_waiting_for_ci"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.deps.ActionUC.ApprovePR(ctx, currentUserID(r), prID, req.Body, ciWait(req.WithoutWaitingForCI)...); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID})
}

func (h *Handler) MergePR(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		Method              string `json:"method"`
		WithoutWaitingForCI bool   `json:"without_waiting_for_ci"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if err := h.deps.ActionUC.MergePR(ctx, currentUserID(r), prID, req.Method, ciWait(req.WithoutWaitingForCI)...); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID})
}

// ciWait turns the request's "without_waiting_for_ci" into the action's option: the user chose to act on
// a PR whose repository runs CI before any check of it reported (the CI is down, say).
func ciWait(withoutWaiting bool) []action.Option {
	if withoutWaiting {
		return []action.Option{action.WithoutWaitingForCI()}
	}
	return nil
}

func (h *Handler) BatchMergePRs(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	var req struct {
		PRIDs  []uint64 `json:"pr_ids"`
		Method string   `json:"method"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}

	completed, err := h.deps.ActionUC.BatchApproveAndMerge(ctx, currentUserID(r), req.PRIDs, req.Method)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "merged_ids": completed})
}

func (h *Handler) SnoozePR(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		Condition string `json:"condition"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	cond := entity.SnoozeCondition(req.Condition)
	if cond == "" {
		cond = entity.SnoozeConditionNextCommit
	}

	if err := h.deps.TriageUC.SnoozePR(ctx, currentUserID(r), prID, cond); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID, "condition": cond})
}

func (h *Handler) ClaimPR(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}

	if err := h.deps.TriageUC.ClaimPR(ctx, currentUserID(r), prID); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID})
}

func (h *Handler) DependabotCommand(w http.ResponseWriter, r *http.Request) {
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var req struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}

	if err := h.deps.ActionUC.RunDependabotCommand(ctx, currentUserID(r), prID, req.Command); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID})
}

// AnalyzePR runs the Dependabot analysis for a PR on demand (cancellable). It needs the GitHub
// App credentials: without them the analysis is not available.
func (h *Handler) AnalyzePR(w http.ResponseWriter, r *http.Request) {
	if h.deps.AnalyzeUC == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dependabot analysis needs the GitHub App credentials", "code": "unavailable"})
		return
	}
	ctx, release := h.beginOperation(r)
	defer release()

	prID, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if _, err := h.deps.AnalyzeUC.AnalyzePRForUser(ctx, currentUserID(r), prID); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pr_id": prID})
}

func (h *Handler) CancelOperation(w http.ResponseWriter, r *http.Request) {
	opID := chi.URLParam(r, "id")
	outcome, err := h.deps.OpRegistry.Cancel(r.Context(), currentUserID(r), opID)
	switch {
	case err != nil:
		writeDomainError(w, err)
	case outcome == operation.Canceled:
		writeJSON(w, http.StatusOK, map[string]any{"canceled": true, "operation_id": opID})
	case outcome == operation.Requested: // another replica may run it: every replica was asked
		writeJSON(w, http.StatusAccepted, map[string]any{"cancel_requested": true, "operation_id": opID})
	default:
		writeDomainError(w, entity.ErrNotFound)
	}
}

// githubPushCommitLimit is how many commits GitHub includes in a push webhook.
const githubPushCommitLimit = 20

func (h *Handler) GitHubWebhook(w http.ResponseWriter, r *http.Request) {
	payload, err := io.ReadAll(io.LimitReader(r.Body, 5*1024*1024))
	if err != nil {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}

	sig := r.Header.Get("X-Hub-Signature-256")
	if err := github.VerifyWebhookSignature(h.deps.WebhookSecret, sig, payload); err != nil {
		writeDomainError(w, err)
		return
	}

	eventType := r.Header.Get("X-GitHub-Event")
	if eventType == "installation" || eventType == "installation_repositories" {
		if err := h.ingestInstallationWebhook(r.Context(), eventType, payload); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if eventType == "check_run" {
		var raw struct {
			CheckRun struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				HeadSHA    string `json:"head_sha"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				DetailsURL string `json:"details_url"`
				Output     struct {
					Title string `json:"title"`
				} `json:"output"`
			} `json:"check_run"`
			Repository struct {
				ID int64 `json:"id"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}
		if err := h.deps.WebhookUC.IngestCheckRunEvent(r.Context(), webhook.CheckRunEventPayload{
			CheckRunID:   raw.CheckRun.ID,
			GitHubRepoID: raw.Repository.ID,
			HeadSHA:      raw.CheckRun.HeadSHA,
			Name:         raw.CheckRun.Name,
			Status:       raw.CheckRun.Status,
			Conclusion:   raw.CheckRun.Conclusion,
			Title:        raw.CheckRun.Output.Title,
			DetailsURL:   raw.CheckRun.DetailsURL,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if eventType == "status" {
		var raw struct {
			ID          int64  `json:"id"`
			SHA         string `json:"sha"`
			Context     string `json:"context"`
			State       string `json:"state"`
			Description string `json:"description"`
			TargetURL   string `json:"target_url"`
			Repository  struct {
				ID int64 `json:"id"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}
		if err := h.deps.WebhookUC.IngestStatusEvent(r.Context(), webhook.StatusEventPayload{
			StatusID:     raw.ID,
			GitHubRepoID: raw.Repository.ID,
			SHA:          raw.SHA,
			Context:      raw.Context,
			State:        raw.State,
			Description:  raw.Description,
			TargetURL:    raw.TargetURL,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if eventType == "push" && h.deps.PushUC != nil {
		var raw struct {
			Ref     string `json:"ref"`
			Deleted bool   `json:"deleted"`
			Commits []struct {
				Added    []string `json:"added"`
				Removed  []string `json:"removed"`
				Modified []string `json:"modified"`
			} `json:"commits"`
			HeadCommit *struct {
				Added    []string `json:"added"`
				Removed  []string `json:"removed"`
				Modified []string `json:"modified"`
			} `json:"head_commit"`
			Repository struct {
				ID            int64  `json:"id"`
				DefaultBranch string `json:"default_branch"`
			} `json:"repository"`
			Sender struct {
				Login string `json:"login"`
			} `json:"sender"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}
		var paths []string
		for _, c := range raw.Commits {
			paths = append(paths, c.Added...)
			paths = append(paths, c.Removed...)
			paths = append(paths, c.Modified...)
		}
		if raw.HeadCommit != nil {
			paths = append(paths, raw.HeadCommit.Added...)
			paths = append(paths, raw.HeadCommit.Removed...)
			paths = append(paths, raw.HeadCommit.Modified...)
		}
		if err := h.deps.PushUC.IngestPushEvent(r.Context(), webhook.PushEventPayload{
			GitHubRepoID:  raw.Repository.ID,
			Ref:           raw.Ref,
			DefaultBranch: raw.Repository.DefaultBranch,
			Deleted:       raw.Deleted,
			ChangedPaths:  paths,
			// GitHub lists at most 20 commits in a push: with that many, the list may be incomplete.
			Truncated:   len(raw.Commits) >= githubPushCommitLimit,
			PusherLogin: raw.Sender.Login,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if eventType == "pull_request_review" && h.deps.ReviewUC != nil {
		var raw struct {
			Action string `json:"action"`
			Review struct {
				ID          int64     `json:"id"`
				State       string    `json:"state"`
				CommitID    string    `json:"commit_id"`
				SubmittedAt time.Time `json:"submitted_at"`
				User        struct {
					Login string `json:"login"`
					Type  string `json:"type"`
				} `json:"user"`
			} `json:"review"`
			PullRequest struct {
				Number int `json:"number"`
			} `json:"pull_request"`
			Repository struct {
				ID int64 `json:"id"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}
		if err := h.deps.ReviewUC.IngestReviewEvent(r.Context(), webhook.ReviewEventPayload{
			Action:        raw.Action,
			GitHubRepoID:  raw.Repository.ID,
			PRNumber:      raw.PullRequest.Number,
			ReviewID:      raw.Review.ID,
			ReviewerLogin: raw.Review.User.Login,
			ReviewerType:  raw.Review.User.Type,
			State:         raw.Review.State,
			CommitSHA:     raw.Review.CommitID,
			SubmittedAt:   raw.Review.SubmittedAt,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	if eventType == "pull_request" {
		var raw struct {
			Action      string `json:"action"`
			Number      int    `json:"number"`
			PullRequest struct {
				ID             int64     `json:"id"`
				Number         int       `json:"number"`
				Title          string    `json:"title"`
				State          string    `json:"state"`
				Draft          bool      `json:"draft"`
				Merged         bool      `json:"merged"`
				HTMLURL        string    `json:"html_url"`
				MergeableState string    `json:"mergeable_state"`
				UpdatedAt      time.Time `json:"updated_at"`
				User           struct {
					Login string `json:"login"`
				} `json:"user"`
				Head struct {
					SHA string `json:"sha"`
				} `json:"head"`
				Base struct {
					Ref string `json:"ref"`
				} `json:"base"`
			} `json:"pull_request"`
			Repository struct {
				ID       int64  `json:"id"`
				FullName string `json:"full_name"`
			} `json:"repository"`
			Sender struct {
				Login string `json:"login"`
			} `json:"sender"`
		}
		if err := json.Unmarshal(payload, &raw); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}

		state := entity.PRStateOpen
		if strings.EqualFold(raw.PullRequest.State, "closed") {
			state = entity.PRStateClosed
		}

		if err := h.deps.WebhookUC.IngestPullRequestEvent(r.Context(), webhook.PullRequestEventPayload{
			Action:         raw.Action,
			GitHubRepoID:   raw.Repository.ID,
			GitHubPRID:     raw.PullRequest.ID,
			Number:         raw.PullRequest.Number,
			Title:          raw.PullRequest.Title,
			AuthorLogin:    raw.PullRequest.User.Login,
			HTMLURL:        raw.PullRequest.HTMLURL,
			IsDraft:        raw.PullRequest.Draft,
			State:          state,
			HeadSHA:        raw.PullRequest.Head.SHA,
			BaseRef:        raw.PullRequest.Base.Ref,
			MergeableState: raw.PullRequest.MergeableState,
			SenderLogin:    raw.Sender.Login,
			Merged:         raw.PullRequest.Merged,
			UpdatedAt:      raw.PullRequest.UpdatedAt,
		}); err != nil {
			writeDomainError(w, err)
			return
		}
	}

	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true})
}

func (h *Handler) beginOperation(r *http.Request) (context.Context, func()) {
	opID := strings.TrimSpace(r.Header.Get("X-Operation-ID"))
	return h.deps.OpRegistry.Begin(r.Context(), currentUserID(r), opID)
}

func parseUintParam(r *http.Request, key string) (uint64, error) {
	raw := chi.URLParam(r, key)
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		return 0, entity.ErrInvalidInput
	}
	return id, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeDomainError answers with a status and a stable "code" the client translates, plus the
// error text (GitHub's own explanation when it refused an action).
func writeDomainError(w http.ResponseWriter, err error) {
	status, code := statusAndCode(err)
	body := map[string]string{"error": displayMessage(err), "code": code}
	var limited *entity.RateLimitedError
	if errors.As(err, &limited) {
		body["retry_at"] = limited.ResetAt.UTC().Format(time.RFC3339) // when the same request will work again
	}
	var providerRetry *entity.BriefRetryError
	if errors.As(err, &providerRetry) && !providerRetry.RetryAt.IsZero() {
		body["retry_at"] = providerRetry.RetryAt.UTC().Format(time.RFC3339) // when the AI provider said to come back
	}
	writeJSON(w, status, body)
}

// statusAndCode maps a domain error to its HTTP status and the stable code the client translates.
func statusAndCode(err error) (int, string) {
	status, code := http.StatusInternalServerError, "internal"
	var busy *entity.BriefRetryError
	switch {
	// "Brief me" failures (ADR-0018), the same codes entity.BriefErrorCode stores on a failed brief.
	case errors.Is(err, entity.ErrBriefOff):
		status, code = http.StatusConflict, "brief_off"
	case errors.Is(err, entity.ErrBriefMisconfigured):
		status, code = http.StatusServiceUnavailable, "brief_misconfigured"
	case errors.Is(err, entity.ErrBriefKeyRefused):
		status, code = http.StatusBadGateway, "brief_key_refused"
	case errors.Is(err, entity.ErrBriefModelNotFound):
		status, code = http.StatusBadGateway, "brief_model_not_found"
	case errors.As(err, &busy):
		status, code = http.StatusBadGateway, "brief_provider_busy"
	case errors.Is(err, entity.ErrBriefProviderUnavailable):
		status, code = http.StatusBadGateway, "brief_provider_unavailable"
	case errors.Is(err, entity.ErrBriefPromptCut):
		status, code = http.StatusBadGateway, "brief_prompt_cut"
	case errors.Is(err, entity.ErrBriefNoCredits):
		status, code = http.StatusBadGateway, "brief_no_credits"
	case errors.Is(err, entity.ErrBriefDailyLimit):
		status, code = http.StatusTooManyRequests, "brief_daily_limit"
	case errors.Is(err, entity.ErrBriefRepositoryDisabled):
		status, code = http.StatusConflict, "brief_repository_disabled"
	case errors.Is(err, entity.ErrOperationCanceled), errors.Is(err, context.Canceled):
		status, code = StatusClientClosedRequest, "canceled"
	case errors.Is(err, entity.ErrRateLimited):
		status, code = http.StatusTooManyRequests, "rate_limited"
	case errors.Is(err, entity.ErrSyncInterrupted):
		status, code = http.StatusServiceUnavailable, "sync_interrupted"
	case errors.Is(err, entity.ErrChecksRunning):
		status, code = http.StatusConflict, "checks_running"
	case errors.Is(err, entity.ErrChecksExpected):
		status, code = http.StatusConflict, "checks_expected"
	case errors.Is(err, entity.ErrOwnPullRequest):
		status, code = http.StatusUnprocessableEntity, "own_pull_request"
	case errors.Is(err, entity.ErrOutcomeUnknown):
		status, code = http.StatusBadGateway, "outcome_unknown"
	case errors.Is(err, entity.ErrGitHubUnavailable):
		status, code = http.StatusBadGateway, "github_unavailable"
	case errors.Is(err, entity.ErrNotAnalysable):
		status, code = http.StatusUnprocessableEntity, "not_analysable"
	case errors.Is(err, entity.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, entity.ErrInvalidInput):
		status, code = http.StatusBadRequest, "invalid_input"
	case errors.Is(err, entity.ErrGitHubTokenExpired):
		status, code = http.StatusUnauthorized, "github_token_expired"
	case errors.Is(err, entity.ErrUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, entity.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, entity.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	}
	return status, code
}

// displayMessage is the error text for the client: GitHub's own explanation without the
// internal category it was wrapped in ("resource conflict: Pull Request is not mergeable").
func displayMessage(err error) string {
	msg := err.Error()
	for _, sentinel := range []error{entity.ErrGitHubTokenExpired, entity.ErrForbidden, entity.ErrConflict, entity.ErrNotFound, entity.ErrUnauthorized} {
		msg = strings.TrimPrefix(msg, sentinel.Error()+": ")
	}
	return msg
}
