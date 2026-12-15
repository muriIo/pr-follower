// Package brief makes "Brief me" briefs (docs/implementation-plan.md §8): an on-demand AI briefing
// of a PR for one reader, from the files they own, the conversation and the repository's rules,
// made by the one provider the operator configured (ADR-0018). Briefs, claims, usage, the
// per-repository switch and the provider status live in the database (ADR-0012).
package brief

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

const (
	// claimStale is when a generation's claim may be taken by another run: past the longest provider
	// call, plus a minute for the GitHub reads before it and for storing the answer.
	claimStale = entity.BriefCallTimeout + time.Minute
	// probeInterval is how often the provider is probed (one replica at a time).
	probeInterval = 30 * time.Minute
	// probeClaimStale frees a probe claim whose replica went away.
	probeClaimStale = 2 * time.Minute
	// usageWindow is the daily limit's window, rolling.
	usageWindow = 24 * time.Hour
)

// runSeq tells apart runs started in the same nanosecond on this replica.
var runSeq atomic.Int64

// Settings is the operator's configuration as the static check left it (no key: only its hint).
type Settings struct {
	Provider, Model, Host, KeyHint string
	// Fingerprint identifies the configuration (service.BriefFingerprint).
	Fingerprint string
	// State is off, misconfigured or unchecked (to be probed).
	State         entity.BriefState
	Problems      []string
	DailyLimit    int
	MaxInputBytes int
}

// Deps are the use case's collaborators. Model is nil when briefs are off or misconfigured.
type Deps struct {
	Settings Settings
	Model    port.BriefModel
	Status   port.BriefStatusStore
	Store    port.BriefStore
	Tokens   port.UserTokenSource
	Follows  interface {
		port.FollowedRepositories
		port.FollowChecker
	}
	Users        port.UserReader
	PRs          port.PullRequestFinder
	ChangedFiles port.ChangedFilesLister
	Reviews      port.ReviewLister
	Readiness    port.ReadinessItemsReader
	Files        port.PullRequestFilesReader
	Conversation port.PullRequestConversationReader
	RuleFiles    port.RepositoryFileAtRefReader
	Events       port.EventPublisher
	// ReplicaID names this replica on a probe claim.
	ReplicaID string
	Now       func() time.Time
}

// UseCase serves briefs, the provider status and the per-repository switch.
//
// replica-local: inFlight joins same-key generations on this replica before the Postgres claim
// dedupes them across replicas; another replica's click only costs a claim attempt.
type UseCase struct {
	d Deps

	mu       sync.Mutex
	inFlight map[entity.BriefKey]chan struct{}
}

// New builds the use case.
func New(d Deps) *UseCase {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &UseCase{d: d, inFlight: map[entity.BriefKey]chan struct{}{}}
}

// View is what the drawer shows for a PR.
type View struct {
	Enabled            bool       `json:"enabled"`
	RepositoryDisabled bool       `json:"repository_disabled"`
	DisabledBy         string     `json:"disabled_by,omitempty"`
	Brief              *BriefView `json:"brief"`
}

// BriefView is one brief for the reader.
type BriefView struct {
	Status     entity.BriefStatus `json:"status"`
	Body       entity.BriefBody   `json:"body"`
	HeadSHA    string             `json:"head_sha"`
	Stale      bool               `json:"stale"`
	Provider   string             `json:"provider"`
	Model      string             `json:"model"`
	Host       string             `json:"host"`
	InputBytes int                `json:"input_bytes"`
	Trimmed    bool               `json:"trimmed"`
	CreatedBy  string             `json:"created_by"`
	CreatedAt  time.Time          `json:"created_at"`
	ErrorCode  string             `json:"error_code,omitempty"`
}

// RepositorySetting is the "Resumos por IA" switch of a repository.
type RepositorySetting struct {
	// Available is false when the operator configured no provider: the switch is hidden.
	Available  bool      `json:"available"`
	Enabled    bool      `json:"enabled"`
	DisabledBy string    `json:"disabled_by,omitempty"`
	DisabledAt time.Time `json:"disabled_at,omitzero"`
}

func (uc *UseCase) off() bool { return uc.d.Settings.State == entity.BriefStateOff }

// Status is the provider status this replica runs with: the static verdict when briefs are off or
// misconfigured, else the shared row of its configuration (unchecked until the first probe).
func (uc *UseCase) Status(ctx context.Context) (entity.BriefProviderStatus, error) {
	if err := ctx.Err(); err != nil {
		return entity.BriefProviderStatus{}, context.Cause(ctx)
	}
	s := uc.d.Settings
	base := entity.BriefProviderStatus{
		Fingerprint: s.Fingerprint, Provider: s.Provider, Model: s.Model, Host: s.Host, KeyHint: s.KeyHint,
		State: s.State, Problems: append([]string{}, s.Problems...),
	}
	if s.State == entity.BriefStateOff || s.State == entity.BriefStateMisconfigured {
		return base, nil
	}
	stored, err := uc.d.Status.GetBriefStatus(ctx, s.Fingerprint)
	if errors.Is(err, entity.ErrNotFound) {
		return base, nil
	}
	if err != nil {
		return entity.BriefProviderStatus{}, err
	}
	stored.Provider, stored.Model, stored.Host, stored.KeyHint = s.Provider, s.Model, s.Host, s.KeyHint
	stored.Problems = mergeProblems(s.Problems, stored.Problems)
	return stored, nil
}

// ProbeIfDue probes the provider when this configuration's next check is due and no other replica
// is probing it, records the result and announces a change (ADR-0011).
func (uc *UseCase) ProbeIfDue(ctx context.Context) error {
	if uc.d.Model == nil {
		return nil
	}
	now := uc.d.Now().UTC()
	base, _ := uc.Status(ctx)
	base.State, base.NextCheckAt = entity.BriefStateUnchecked, now
	claimed, err := uc.d.Status.ClaimBriefProbe(ctx, base, uc.d.ReplicaID, now, now.Add(-probeClaimStale))
	if err != nil || !claimed {
		return err
	}
	return uc.recordProbe(ctx, uc.d.Model.Probe(ctx))
}

// ProbeNow probes at once (server -check-config) and returns the resulting state.
func (uc *UseCase) ProbeNow(ctx context.Context) (entity.BriefState, error) {
	if uc.d.Model == nil {
		return uc.d.Settings.State, nil
	}
	probeErr := uc.d.Model.Probe(ctx)
	state, ok := entity.BriefStateOf(probeErr)
	if !ok {
		return "", probeErr
	}
	return state, probeErr
}

func (uc *UseCase) recordProbe(ctx context.Context, probeErr error) error {
	state, ok := entity.BriefStateOf(probeErr)
	if !ok { // cancelled: nothing learned
		return probeErr
	}
	return uc.saveState(ctx, state)
}

// saveState records the provider state and announces a real change.
func (uc *UseCase) saveState(ctx context.Context, state entity.BriefState) error {
	now := uc.d.Now().UTC()
	st, _ := uc.Status(ctx)
	st.State, st.CheckedAt, st.NextCheckAt = state, now, now.Add(probeInterval)
	st.Problems = append([]string{}, uc.d.Settings.Problems...)
	if state != entity.BriefStateReady {
		st.Problems = append(st.Problems, string(state))
	}
	changed, err := uc.d.Status.SaveBriefStatus(ctx, st)
	if err != nil || !changed {
		return err
	}
	slog.Info("brief: provider state changed", "provider", st.Provider, "model", st.Model, "host", st.Host, "state", state)
	return uc.d.Events.Publish(ctx, entity.ActivityEvent{
		ID: fmt.Sprintf("brief-status-%s-%d", state, now.UnixNano()), Type: entity.EventBriefStatusChanged,
		Params: map[string]string{"state": string(state)}, OccurredAt: now,
	})
}

// RunProbes probes after start and whenever the next check is due, until ctx ends.
func (uc *UseCase) RunProbes(ctx context.Context, tick time.Duration) {
	if uc.d.Model == nil {
		return
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		if err := uc.ProbeIfDue(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("brief: probing the provider failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// target is what a request resolves to: the repository the user follows, the stored PR, and the
// reader's owned files at its head.
type target struct {
	repo  entity.Repository
	pr    entity.PullRequest
	owned []string
	key   entity.BriefKey
}

func (uc *UseCase) resolve(ctx context.Context, user entity.User, fullName string, number int, locale string) (target, error) {
	if err := ctx.Err(); err != nil {
		return target{}, context.Cause(ctx)
	}
	if number <= 0 {
		return target{}, entity.ErrInvalidInput
	}
	followed, err := uc.d.Follows.ListFollowedByUser(ctx, user.ID)
	if err != nil {
		return target{}, err
	}
	var t target
	found := false
	for _, r := range followed {
		if strings.EqualFold(r.FullName, fullName) {
			t.repo, found = r, true
			break
		}
	}
	if !found {
		return target{}, entity.ErrNotFound
	}
	pr, err := uc.d.PRs.GetByRepoAndNumber(ctx, t.repo.ID, number)
	if err != nil {
		return target{}, err
	}
	t.pr = *pr
	files, err := uc.d.ChangedFiles.ListChangedFiles(ctx, []uint64{pr.ID})
	if err != nil {
		return target{}, err
	}
	for _, f := range service.EvaluateCodeownersForUser(t.repo.CachedCodeownersRules, files[pr.ID].Files, user).OwnedFiles {
		t.owned = append(t.owned, f.Path)
	}
	t.key = entity.BriefKey{PullRequestID: pr.ID, HeadSHA: pr.HeadSHA, OwnedFilesHash: service.OwnedFilesHash(t.owned), Locale: normalizeLocale(locale)}
	return t, nil
}

func normalizeLocale(locale string) string {
	if locale == "en-US" {
		return locale
	}
	return "pt-BR"
}

// Get returns the reader's brief of PR #number: the one for the current head, or the newest of an
// older head marked stale; none when there is none. Briefs off: Enabled false.
func (uc *UseCase) Get(ctx context.Context, user entity.User, fullName string, number int, locale string) (View, error) {
	if uc.off() {
		return View{}, nil
	}
	t, err := uc.resolve(ctx, user, fullName, number, locale)
	if err != nil {
		return View{}, err
	}
	view := View{Enabled: true}
	if optout, err := uc.d.Store.GetBriefOptout(ctx, t.repo.ID); err == nil {
		view.RepositoryDisabled, view.DisabledBy = true, optout.DisabledBy
		return view, nil
	} else if !errors.Is(err, entity.ErrNotFound) {
		return View{}, err
	}
	b, err := uc.d.Store.GetBrief(ctx, t.key)
	if errors.Is(err, entity.ErrNotFound) {
		b, err = uc.d.Store.LatestBrief(ctx, t.pr.ID, t.key.OwnedFilesHash, t.key.Locale)
	}
	if errors.Is(err, entity.ErrNotFound) {
		return view, nil
	}
	if err != nil {
		return View{}, err
	}
	view.Brief, err = uc.briefView(ctx, t, b)
	return view, err
}

// abandoned: a generation whose replica went away before ending it.
func (uc *UseCase) abandoned(b entity.Brief) bool {
	return b.Status == entity.BriefGenerating && b.ClaimedAt.Before(uc.d.Now().UTC().Add(-claimStale))
}

// settled reads an abandoned generation as it would have ended: the brief it was replacing is still
// there, otherwise it failed.
func (uc *UseCase) settled(b entity.Brief) entity.Brief {
	if !uc.abandoned(b) {
		return b
	}
	if b.Kept {
		b.Status, b.Kept = entity.BriefReady, false
	} else {
		b.Status, b.ErrorCode = entity.BriefFailed, "brief_provider_unavailable"
	}
	return b
}

func (uc *UseCase) briefView(ctx context.Context, t target, b entity.Brief) (*BriefView, error) {
	b = uc.settled(b)
	v := &BriefView{
		Status: b.Status, Body: b.Body, HeadSHA: b.HeadSHA, Provider: b.Provider, Model: b.Model, Host: b.Host, InputBytes: b.InputBytes,
		Trimmed: b.Trimmed, CreatedBy: b.CreatedBy, CreatedAt: b.CreatedAt, ErrorCode: b.ErrorCode,
	}
	if b.Status != entity.BriefReady {
		return v, nil
	}
	v.Stale = b.HeadSHA != t.pr.HeadSHA
	if !v.Stale {
		reviews, err := uc.d.Reviews.ListReviews(ctx, []uint64{t.pr.ID})
		if err != nil {
			return nil, err
		}
		for _, r := range reviews[t.pr.ID] {
			if r.SubmittedAt.After(b.CreatedAt) {
				v.Stale = true
				break
			}
		}
	}
	return v, nil
}

// refusal is why the configuration cannot make briefs right now (nil when it may try).
func (uc *UseCase) refusal(ctx context.Context) error {
	switch uc.d.Settings.State {
	case entity.BriefStateOff:
		return entity.ErrBriefOff
	case entity.BriefStateMisconfigured:
		return entity.ErrBriefMisconfigured
	}
	st, err := uc.Status(ctx)
	if err != nil {
		return err
	}
	switch st.State {
	case entity.BriefStateKeyRefused:
		return entity.ErrBriefKeyRefused
	case entity.BriefStateModelNotFound:
		return entity.ErrBriefModelNotFound
	}
	return nil // ready, unchecked or unreachable: try (the provider may be back)
}

// Generate makes the reader's brief of PR #number, or returns the one there is: a ready brief for
// the same head, owned files and locale costs nothing unless replace ("Gerar de novo"); a
// generation already running (on any replica) is joined. Cancelling ctx releases the claim and
// the generation is not counted against the daily limit (ADR-0007).
func (uc *UseCase) Generate(ctx context.Context, user entity.User, fullName string, number int, locale string, replace bool) (View, error) {
	if err := uc.refusal(ctx); err != nil {
		return View{}, err
	}
	t, err := uc.resolve(ctx, user, fullName, number, locale)
	if err != nil {
		return View{}, err
	}
	if _, err := uc.d.Store.GetBriefOptout(ctx, t.repo.ID); err == nil {
		return View{}, entity.ErrBriefRepositoryDisabled
	} else if !errors.Is(err, entity.ErrNotFound) {
		return View{}, err
	}
	if existing, err := uc.d.Store.GetBrief(ctx, t.key); err == nil {
		existing = uc.settled(existing)
		if existing.Status == entity.BriefGenerating || (existing.Status == entity.BriefReady && !replace) {
			return uc.viewOf(ctx, t, existing)
		}
	} else if !errors.Is(err, entity.ErrNotFound) {
		return View{}, err
	}

	used, err := uc.d.Store.CountBriefUsage(ctx, user.ID, uc.d.Now().Add(-usageWindow))
	if err != nil {
		return View{}, err
	}
	if used >= uc.d.Settings.DailyLimit {
		return View{}, entity.ErrBriefDailyLimit
	}

	release, joined := uc.join(ctx, t.key)
	if joined {
		return uc.current(ctx, t)
	}
	defer release()

	now := uc.d.Now().UTC()
	runID := fmt.Sprintf("brief-%s-%d-%d-%d-%d", uc.d.ReplicaID, t.pr.ID, user.ID, now.UnixNano(), runSeq.Add(1))
	claimed, err := uc.d.Store.ClaimBrief(ctx, entity.Brief{BriefKey: t.key, RunID: runID, CreatedBy: user.Login, ClaimedAt: now},
		replace, now.Add(-claimStale))
	if err != nil {
		return View{}, err
	}
	if !claimed {
		return uc.current(ctx, t)
	}
	b, err := uc.generate(ctx, user, t, runID)
	if err != nil {
		return View{}, err
	}
	return uc.viewOf(ctx, t, b)
}

// join makes same-key generations on this replica wait for the first; joined is true for a
// caller that waited (it then reads what the first one stored).
func (uc *UseCase) join(ctx context.Context, key entity.BriefKey) (release func(), joined bool) {
	uc.mu.Lock()
	if wait, busy := uc.inFlight[key]; busy {
		uc.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
		}
		return func() {}, true
	}
	done := make(chan struct{})
	uc.inFlight[key] = done
	uc.mu.Unlock()
	return func() {
		uc.mu.Lock()
		delete(uc.inFlight, key)
		uc.mu.Unlock()
		close(done)
	}, false
}

func (uc *UseCase) current(ctx context.Context, t target) (View, error) {
	b, err := uc.d.Store.GetBrief(ctx, t.key)
	if err != nil {
		return View{}, err
	}
	return uc.viewOf(ctx, t, b)
}

func (uc *UseCase) viewOf(ctx context.Context, t target, b entity.Brief) (View, error) {
	v, err := uc.briefView(ctx, t, b)
	if err != nil {
		return View{}, err
	}
	return View{Enabled: true, Brief: v}, nil
}

// generate runs a claimed generation to its end. A cancel or a GitHub failure releases the claim
// (nothing was spent); a provider failure is stored as a failed brief with its code. Either way a
// brief that was being replaced stays.
func (uc *UseCase) generate(ctx context.Context, user entity.User, t target, runID string) (entity.Brief, error) {
	prompt, err := uc.buildPrompt(ctx, user, t)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		uc.release(ctx, t, runID)
		return entity.Brief{}, err
	}
	text, err := uc.d.Model.Brief(ctx, prompt)
	if ctx.Err() != nil {
		uc.release(ctx, t, runID)
		return entity.Brief{}, context.Cause(ctx)
	}
	// The outcome is stored even if the request goes away now.
	store := context.WithoutCancel(ctx)
	b := entity.Brief{
		BriefKey: t.key, RunID: runID, Provider: uc.d.Settings.Provider, Model: uc.d.Settings.Model, Host: uc.d.Settings.Host,
		InputBytes: prompt.InputBytes, Trimmed: prompt.Trimmed, CreatedAt: uc.d.Now().UTC(), CreatedBy: user.Login,
	}
	if err != nil {
		b.Status, b.ErrorCode = entity.BriefFailed, entity.BriefErrorCode(err)
		if b.ErrorCode == "" {
			b.ErrorCode = "brief_provider_unavailable"
		}
		slog.Warn("brief: the provider made no brief", "provider", b.Provider, "model", b.Model, "host", b.Host,
			"code", b.ErrorCode, "input_bytes", b.InputBytes, "err", loggable(err, prompt))
		restored, ferr := uc.d.Store.RestoreBrief(store, t.key, runID)
		if ferr == nil && !restored {
			_, ferr = uc.d.Store.FinishBrief(store, b)
		}
		if ferr != nil {
			slog.Warn("brief: storing a failed brief failed", "err", ferr)
		}
		// A refused key or a missing model moves the provider state at once.
		if errors.Is(err, entity.ErrBriefKeyRefused) || errors.Is(err, entity.ErrBriefModelNotFound) {
			state, _ := entity.BriefStateOf(err)
			if serr := uc.saveState(store, state); serr != nil {
				slog.Warn("brief: recording the provider state failed", "err", serr)
			}
		}
		uc.announceEnd(store, t, string(b.Status))
		return entity.Brief{}, err
	}
	b.Status, b.Body = entity.BriefReady, service.ParseBriefAnswer(text.Text)
	held, err := uc.d.Store.FinishBrief(store, b)
	if err != nil {
		return entity.Brief{}, err
	}
	if held {
		if err := uc.d.Store.RecordBriefUsage(store, user.ID, runID, b.CreatedAt); err != nil {
			slog.Warn("brief: recording usage failed", "err", err)
		}
		uc.announceEnd(store, t, string(b.Status))
	}
	return uc.d.Store.GetBrief(store, t.key)
}

// loggable is a provider's error without any of the prompt: some servers quote the request they
// refuse, and a company's code does not belong in the log (ADR-0018).
func loggable(err error, prompt entity.BriefPrompt) string {
	const quote = 24 // bytes in a row that are no coincidence
	msg := err.Error()
	for i := 0; i+quote <= len(msg); i++ {
		if strings.Contains(prompt.User, msg[i:i+quote]) {
			return "withheld: the provider's answer quotes the prompt"
		}
	}
	return msg
}

// release ends a run that made no brief, even when its request was cancelled, and tells the readers
// waiting on it. A run that had lost its claim changed nothing, so it says nothing (ADR-0011).
func (uc *UseCase) release(ctx context.Context, t target, runID string) {
	ctx = context.WithoutCancel(ctx)
	held, err := uc.d.Store.ReleaseBrief(ctx, t.key, runID)
	if err != nil {
		slog.Warn("brief: releasing a claim failed", "err", err)
	}
	if held {
		uc.announceEnd(ctx, t, "released")
	}
}

func (uc *UseCase) announceEnd(ctx context.Context, t target, status string) {
	now := uc.d.Now().UTC()
	if err := uc.d.Events.Publish(ctx, entity.ActivityEvent{
		ID: fmt.Sprintf("brief-ready-%d-%d", t.pr.ID, now.UnixNano()), Type: entity.EventBriefReady,
		RepositoryID: t.repo.ID, RepositoryName: t.repo.FullName, PullRequestID: t.pr.ID, PRNumber: t.pr.Number,
		Params: map[string]string{"status": status}, OccurredAt: now,
	}); err != nil {
		slog.Warn("brief: announcing a finished brief failed", "err", err)
	}
}

// buildPrompt reads what §8 lists, with the reader's token, checking for a cancel before each read.
func (uc *UseCase) buildPrompt(ctx context.Context, user entity.User, t target) (entity.BriefPrompt, error) {
	token, err := uc.d.Tokens.AccessToken(ctx, user.ID)
	if err != nil {
		return entity.BriefPrompt{}, err
	}
	if err := ctx.Err(); err != nil {
		return entity.BriefPrompt{}, context.Cause(ctx)
	}
	files, err := uc.d.Files.ListPullRequestFiles(ctx, token, t.repo.Owner, t.repo.Name, t.pr.Number)
	if err != nil {
		return entity.BriefPrompt{}, err
	}
	if err := ctx.Err(); err != nil {
		return entity.BriefPrompt{}, context.Cause(ctx)
	}
	conv, err := uc.d.Conversation.ReadPullRequestConversation(ctx, token, t.repo.Owner, t.repo.Name, t.pr.Number)
	if err != nil {
		return entity.BriefPrompt{}, err
	}
	rules, err := uc.ruleFiles(ctx, token, t, conv.BaseRef)
	if err != nil {
		return entity.BriefPrompt{}, err
	}
	owned := make(map[string]bool, len(t.owned))
	for _, p := range t.owned {
		owned[p] = true
	}
	return service.BuildBriefPrompt(service.BriefPromptInput{
		Repository: t.repo.FullName, Conversation: conv, Files: files,
		Owned: func(path string) bool { return owned[path] }, RuleFiles: rules,
		Locale: t.key.Locale, MaxInputBytes: uc.d.Settings.MaxInputBytes,
	}), nil
}

// briefRuleItems are the readiness items whose evidence files are the repository's rules.
var briefRuleItems = []entity.ReadinessItemKey{entity.ReadinessAgentGuidelines, entity.ReadinessPRTemplate}

// ruleFiles reads the rule files the readiness check found, at the PR's base branch (so a PR
// cannot rewrite the rules that brief its own review). A file gone at the base is skipped.
func (uc *UseCase) ruleFiles(ctx context.Context, token string, t target, baseRef string) ([]entity.BriefRuleFile, error) {
	if baseRef == "" {
		baseRef = t.pr.BaseRef
	}
	if baseRef == "" {
		baseRef = t.repo.DefaultBranch
	}
	items, err := uc.d.Readiness.ListReadinessItems(ctx, []uint64{t.repo.ID})
	if err != nil {
		return nil, err
	}
	var out []entity.BriefRuleFile
	for _, item := range items[t.repo.ID] {
		if item.EvidencePath == "" || !containsKey(briefRuleItems, item.Key) {
			continue
		}
		if err := ctx.Err(); err != nil {
			return nil, context.Cause(ctx)
		}
		raw, err := uc.d.RuleFiles.GetRepositoryFileAt(ctx, token, t.repo.Owner, t.repo.Name, item.EvidencePath, baseRef)
		if errors.Is(err, entity.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, entity.BriefRuleFile{Path: item.EvidencePath, Content: string(raw)})
	}
	return out, nil
}

func containsKey(keys []entity.ReadinessItemKey, k entity.ReadinessItemKey) bool {
	for _, key := range keys {
		if key == k {
			return true
		}
	}
	return false
}

// RepositorySetting is the "Resumos por IA" switch of a repository the user follows.
func (uc *UseCase) RepositorySetting(ctx context.Context, userID, repositoryID uint64) (RepositorySetting, error) {
	if err := uc.requireFollower(ctx, userID, repositoryID); err != nil {
		return RepositorySetting{}, err
	}
	if uc.off() {
		return RepositorySetting{}, nil
	}
	optout, err := uc.d.Store.GetBriefOptout(ctx, repositoryID)
	if errors.Is(err, entity.ErrNotFound) {
		return RepositorySetting{Available: true, Enabled: true}, nil
	}
	if err != nil {
		return RepositorySetting{}, err
	}
	return RepositorySetting{Available: true, DisabledBy: optout.DisabledBy, DisabledAt: optout.DisabledAt}, nil
}

// SetRepositoryEnabled turns briefs on or off for a repository the user follows, for its whole
// team. Only a real change goes on the timeline (ADR-0011).
func (uc *UseCase) SetRepositoryEnabled(ctx context.Context, userID, repositoryID uint64, enabled bool) error {
	if err := uc.requireFollower(ctx, userID, repositoryID); err != nil {
		return err
	}
	if uc.off() {
		return entity.ErrBriefOff
	}
	user, err := uc.d.Users.GetByID(ctx, userID)
	if err != nil {
		return err
	}
	now := uc.d.Now().UTC()
	var changed bool
	typ := entity.EventBriefEnabled
	if enabled {
		changed, err = uc.d.Store.EnableBriefs(ctx, repositoryID)
	} else {
		typ = entity.EventBriefDisabled
		changed, err = uc.d.Store.DisableBriefs(ctx, entity.BriefOptout{RepositoryID: repositoryID, DisabledBy: user.Login, DisabledAt: now}, userID)
	}
	if err != nil || !changed {
		return err
	}
	followed, err := uc.d.Follows.ListFollowedByUser(ctx, userID)
	if err != nil {
		return err
	}
	name := ""
	for _, r := range followed {
		if r.ID == repositoryID {
			name = r.FullName
		}
	}
	return uc.d.Events.Publish(ctx, entity.ActivityEvent{
		ID: fmt.Sprintf("%s-%d-%d", typ, repositoryID, now.UnixNano()), Type: typ, RepositoryID: repositoryID,
		RepositoryName: name, ActorLogin: user.Login, OccurredAt: now,
	})
}

func (uc *UseCase) requireFollower(ctx context.Context, userID, repositoryID uint64) error {
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	ok, err := uc.d.Follows.IsFollowing(ctx, userID, repositoryID)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: repository %d", entity.ErrNotFound, repositoryID)
	}
	return nil
}

// mergeProblems is the static problems (warnings) followed by the probe's, without repeats.
func mergeProblems(static, probed []string) []string {
	out := append([]string{}, static...)
	for _, p := range probed {
		if !containsString(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
