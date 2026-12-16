package brief_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/brief"
)

// ---- fakes ----

type fakeModel struct {
	mu      sync.Mutex
	prompts []entity.BriefPrompt
	answer  string
	err     error
	probe   error
	probes  int
	block   chan struct{} // when set, Brief waits on it or the context
}

func (m *fakeModel) Brief(ctx context.Context, p entity.BriefPrompt) (entity.BriefText, error) {
	m.mu.Lock()
	m.prompts = append(m.prompts, p)
	block := m.block
	m.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return entity.BriefText{}, context.Cause(ctx)
		}
	}
	return entity.BriefText{Text: m.answer}, m.err
}

func (m *fakeModel) Probe(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.probes++
	return m.probe
}

func (m *fakeModel) calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.prompts)
}

type memStore struct {
	mu      sync.Mutex
	briefs  map[entity.BriefKey]entity.Brief
	usage   map[string]time.Time
	optouts map[uint64]entity.BriefOptout
	status  map[string]entity.BriefProviderStatus
	claims  map[string]time.Time
	// loseClaims: another run has taken every claim over by the time its holder releases it.
	loseClaims bool
}

func newMemStore() *memStore {
	return &memStore{briefs: map[entity.BriefKey]entity.Brief{}, usage: map[string]time.Time{},
		optouts: map[uint64]entity.BriefOptout{}, status: map[string]entity.BriefProviderStatus{}, claims: map[string]time.Time{}}
}

func (s *memStore) GetBrief(_ context.Context, k entity.BriefKey) (entity.Brief, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.briefs[k]
	if !ok {
		return entity.Brief{}, entity.ErrNotFound
	}
	return b, nil
}

func (s *memStore) LatestBrief(_ context.Context, prID uint64, hash, locale string) (entity.Brief, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *entity.Brief
	for _, b := range s.briefs {
		if b.PullRequestID == prID && b.OwnedFilesHash == hash && b.Locale == locale && (best == nil || b.CreatedAt.After(best.CreatedAt)) {
			b := b
			best = &b
		}
	}
	if best == nil {
		return entity.Brief{}, entity.ErrNotFound
	}
	return *best, nil
}

func (s *memStore) ClaimBrief(_ context.Context, b entity.Brief, replace bool, staleBefore time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.briefs[b.BriefKey]
	if ok && !(cur.Status == entity.BriefFailed || (cur.Status == entity.BriefGenerating && cur.ClaimedAt.Before(staleBefore)) || (cur.Status == entity.BriefReady && replace)) {
		return false, nil
	}
	if cur.Status == entity.BriefReady || cur.Kept { // the brief there is stays until the new one
		cur.Status, cur.Kept, cur.RunID, cur.ClaimedAt = entity.BriefGenerating, true, b.RunID, b.ClaimedAt
		s.briefs[b.BriefKey] = cur
		return true, nil
	}
	b.Status, b.CreatedAt = entity.BriefGenerating, b.ClaimedAt
	s.briefs[b.BriefKey] = b
	return true, nil
}

func (s *memStore) FinishBrief(_ context.Context, b entity.Brief) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.briefs[b.BriefKey]
	if !ok || cur.Status != entity.BriefGenerating || cur.RunID != b.RunID {
		return false, nil
	}
	s.briefs[b.BriefKey] = b
	return true, nil
}

func (s *memStore) RestoreBrief(_ context.Context, k entity.BriefKey, run string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.briefs[k]
	if !ok || cur.Status != entity.BriefGenerating || cur.RunID != run || !cur.Kept {
		return false, nil
	}
	cur.Status, cur.Kept = entity.BriefReady, false
	s.briefs[k] = cur
	return true, nil
}

func (s *memStore) ReleaseBrief(ctx context.Context, k entity.BriefKey, run string) (bool, error) {
	if s.loseClaims {
		return false, nil
	}
	if ok, _ := s.RestoreBrief(ctx, k, run); ok {
		return true, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.briefs[k]
	if !ok || cur.Status != entity.BriefGenerating || cur.RunID != run {
		return false, nil
	}
	delete(s.briefs, k)
	return true, nil
}

func (s *memStore) RecordBriefUsage(_ context.Context, user uint64, run string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.usage[fmt.Sprintf("%d/%s", user, run)] = at
	return nil
}

func (s *memStore) CountBriefUsage(_ context.Context, user uint64, since time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, at := range s.usage {
		if strings.HasPrefix(k, fmt.Sprintf("%d/", user)) && !at.Before(since) {
			n++
		}
	}
	return n, nil
}

func (s *memStore) GetBriefOptout(_ context.Context, repo uint64) (entity.BriefOptout, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.optouts[repo]
	if !ok {
		return entity.BriefOptout{}, entity.ErrNotFound
	}
	return o, nil
}

func (s *memStore) DisableBriefs(_ context.Context, o entity.BriefOptout, _ uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.optouts[o.RepositoryID]; ok {
		return false, nil
	}
	s.optouts[o.RepositoryID] = o
	return true, nil
}

func (s *memStore) EnableBriefs(_ context.Context, repo uint64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.optouts[repo]
	delete(s.optouts, repo)
	return ok, nil
}

func (s *memStore) GetBriefStatus(_ context.Context, fp string) (entity.BriefProviderStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.status[fp]
	if !ok {
		return entity.BriefProviderStatus{}, entity.ErrNotFound
	}
	return st, nil
}

func (s *memStore) SaveBriefStatus(_ context.Context, st entity.BriefProviderStatus) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.status[st.Fingerprint]
	s.status[st.Fingerprint] = st
	delete(s.claims, st.Fingerprint)
	return prev.State != st.State || !slices.Equal(prev.Problems, st.Problems), nil
}

func (s *memStore) ClaimBriefProbe(_ context.Context, st entity.BriefProviderStatus, _ string, now, staleBefore time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.status[st.Fingerprint]
	if !ok {
		st.NextCheckAt = now
		s.status[st.Fingerprint] = st
		cur = st
	}
	if cur.NextCheckAt.After(now) {
		return false, nil
	}
	if at, held := s.claims[st.Fingerprint]; held && !at.Before(staleBefore) {
		return false, nil
	}
	s.claims[st.Fingerprint] = now
	return true, nil
}

type fakeGitHub struct {
	files     []entity.ChangedFile
	conv      entity.PullRequestConversation
	err       error             // fails ListPullRequestFiles
	ruleFiles map[string]string // "path@ref" -> content
	reads     []string
}

func (g *fakeGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]entity.ChangedFile, error) {
	return g.files, g.err
}

func (g *fakeGitHub) ReadPullRequestConversation(context.Context, string, string, string, int) (entity.PullRequestConversation, error) {
	return g.conv, nil
}

func (g *fakeGitHub) GetRepositoryFileAt(_ context.Context, _, _, _, path, ref string) ([]byte, error) {
	g.reads = append(g.reads, path+"@"+ref)
	content, ok := g.ruleFiles[path+"@"+ref]
	if !ok {
		return nil, entity.ErrNotFound
	}
	return []byte(content), nil
}

type world struct {
	repos    map[uint64]entity.Repository
	follows  map[uint64][]uint64 // user -> repos
	users    map[uint64]entity.User
	prs      map[string]entity.PullRequest
	changed  map[uint64]entity.PRChangedFiles
	reviews  map[uint64][]entity.PullRequestReview
	evidence map[uint64][]entity.ReadinessItem
}

func (w *world) ListFollowedByUser(_ context.Context, user uint64) ([]entity.Repository, error) {
	var out []entity.Repository
	for _, id := range w.follows[user] {
		out = append(out, w.repos[id])
	}
	return out, nil
}

func (w *world) IsFollowing(_ context.Context, user, repo uint64) (bool, error) {
	return slices.Contains(w.follows[user], repo), nil
}

func (w *world) GetByID(_ context.Context, id uint64) (*entity.User, error) {
	u, ok := w.users[id]
	if !ok {
		return nil, entity.ErrNotFound
	}
	return &u, nil
}

func (w *world) GetByRepoAndNumber(_ context.Context, repo uint64, number int) (*entity.PullRequest, error) {
	pr, ok := w.prs[fmt.Sprintf("%d#%d", repo, number)]
	if !ok {
		return nil, entity.ErrNotFound
	}
	return &pr, nil
}

func (w *world) ListChangedFiles(_ context.Context, ids []uint64) (map[uint64]entity.PRChangedFiles, error) {
	out := map[uint64]entity.PRChangedFiles{}
	for _, id := range ids {
		if f, ok := w.changed[id]; ok {
			out[id] = f
		}
	}
	return out, nil
}

func (w *world) ListReviews(_ context.Context, ids []uint64) (map[uint64][]entity.PullRequestReview, error) {
	out := map[uint64][]entity.PullRequestReview{}
	for _, id := range ids {
		out[id] = w.reviews[id]
	}
	return out, nil
}

func (w *world) ListReadinessItems(_ context.Context, ids []uint64) (map[uint64][]entity.ReadinessItem, error) {
	out := map[uint64][]entity.ReadinessItem{}
	for _, id := range ids {
		out[id] = w.evidence[id]
	}
	return out, nil
}

type tokens struct{}

func (tokens) AccessToken(context.Context, uint64) (string, error) { return "ghu_x", nil }

type events struct {
	mu  sync.Mutex
	got []entity.ActivityEvent
}

func (e *events) Publish(_ context.Context, ev entity.ActivityEvent) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.got = append(e.got, ev)
	return nil
}

func (e *events) types() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []string
	for _, ev := range e.got {
		out = append(out, ev.Type)
	}
	return out
}

// ---- fixture ----

var (
	ana   = entity.User{ID: 1, Login: "ana"}
	bruno = entity.User{ID: 2, Login: "bruno"}
	t0    = time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
)

type fixture struct {
	uc     *brief.UseCase
	model  *fakeModel
	store  *memStore
	gh     *fakeGitHub
	w      *world
	events *events
	now    time.Time
}

func newFixture(t *testing.T, mutate ...func(*brief.Settings)) *fixture {
	t.Helper()
	settings := brief.Settings{
		Provider: "anthropic", Model: "claude-sonnet-5-5", Host: "api.anthropic.com", KeyHint: "…abcd", Fingerprint: "fp",
		State: entity.BriefStateUnchecked, DailyLimit: 3, MaxInputBytes: 200_000,
	}
	for _, m := range mutate {
		m(&settings)
	}
	repo := entity.Repository{ID: 10, Owner: "acme", Name: "web", FullName: "acme/web", DefaultBranch: "main",
		CachedCodeownersRules: []entity.CodeownerRule{{Pattern: "/pay/", Owners: []string{"@ana", "@bruno"}}}}
	w := &world{
		repos:   map[uint64]entity.Repository{10: repo},
		follows: map[uint64][]uint64{1: {10}, 2: {10}},
		users:   map[uint64]entity.User{1: ana, 2: bruno},
		prs:     map[string]entity.PullRequest{"10#5": {ID: 50, RepositoryID: 10, Number: 5, Title: "Retries", HeadSHA: "head1", BaseRef: "main"}},
		changed: map[uint64]entity.PRChangedFiles{50: {PullRequestID: 50, HeadSHA: "head1", Files: []entity.ChangedFile{{Path: "pay/client.go"}, {Path: "docs/x.md"}}}},
		reviews: map[uint64][]entity.PullRequestReview{},
		evidence: map[uint64][]entity.ReadinessItem{10: {
			{Key: entity.ReadinessAgentGuidelines, State: entity.ReadinessDone, EvidencePath: "AGENTS.md"},
			{Key: entity.ReadinessPRTemplate, State: entity.ReadinessDone, EvidencePath: ".github/pull_request_template.md"},
			{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: ".github/CODEOWNERS"},
		}},
	}
	gh := &fakeGitHub{
		files: []entity.ChangedFile{
			{Path: "pay/client.go", Additions: 3, Patch: "+OWNED PATCH"},
			{Path: "docs/x.md", Additions: 1, Patch: "+OTHER PATCH"},
		},
		conv:      entity.PullRequestConversation{Title: "Retries", BaseRef: "release", HeadSHA: "head1"},
		ruleFiles: map[string]string{"AGENTS.md@release": "RULES AT BASE", "AGENTS.md@head1": "RULES AT HEAD"},
	}
	f := &fixture{model: &fakeModel{answer: `{"summary":["Adds retries."],"risks":["double charge"]}`}, store: newMemStore(), gh: gh, w: w, events: &events{}, now: t0}
	model := f.model
	if settings.State == entity.BriefStateOff || settings.State == entity.BriefStateMisconfigured {
		model = nil
	}
	deps := brief.Deps{
		Settings: settings, Status: f.store, Store: f.store, Tokens: tokens{}, Follows: w, Users: w, PRs: w,
		ChangedFiles: w, Reviews: w, Readiness: w, Files: gh, Conversation: gh, RuleFiles: gh,
		Events: f.events, ReplicaID: "replica-a", Now: func() time.Time { return f.now },
	}
	if model != nil {
		deps.Model = model
	}
	f.uc = brief.New(deps)
	return f
}

// ---- tests ----

func TestBrief_OffMeansNoBriefsAndNoCalls(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(s *brief.Settings) { *s = brief.Settings{State: entity.BriefStateOff} })
	view, err := f.uc.Get(context.Background(), ana, "acme/web", 5, "pt-BR")
	if err != nil || view.Enabled {
		t.Fatalf("off: %+v %v", view, err)
	}
	if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrBriefOff) {
		t.Fatalf("err = %v", err)
	}
	st, _ := f.uc.Status(context.Background())
	if st.State != entity.BriefStateOff {
		t.Fatalf("status %+v", st)
	}
}

func TestBrief_MisconfiguredRefusesWithItsProblems(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(s *brief.Settings) {
		s.State, s.Problems = entity.BriefStateMisconfigured, []string{"key_missing"}
	})
	if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrBriefMisconfigured) {
		t.Fatalf("err = %v", err)
	}
	st, _ := f.uc.Status(context.Background())
	if st.State != entity.BriefStateMisconfigured || st.Problems[0] != "key_missing" || st.Provider != "anthropic" {
		t.Fatalf("status %+v", st)
	}
}

func TestBrief_OnlyFollowersGetBriefs(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	stranger := entity.User{ID: 9, Login: "eve"}
	if _, err := f.uc.Generate(context.Background(), stranger, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := f.uc.Get(context.Background(), stranger, "acme/web", 5, "pt-BR"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_GeneratesFromOwnedFilesConversationAndBaseRules(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	view, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false)
	if err != nil {
		t.Fatal(err)
	}
	if view.Brief == nil || view.Brief.Status != entity.BriefReady || view.Brief.Body.Summary[0] != "Adds retries." ||
		view.Brief.Provider != "anthropic" || view.Brief.Model != "claude-sonnet-5-5" || view.Brief.Host != "api.anthropic.com" || view.Brief.HeadSHA != "head1" || view.Brief.Stale {
		t.Fatalf("view: %+v", view.Brief)
	}
	p := f.model.prompts[0]
	if !strings.Contains(p.User, "+OWNED PATCH") || strings.Contains(p.User, "+OTHER PATCH") {
		t.Fatal("only the reader's owned patches are sent")
	}
	if !strings.Contains(p.User, "RULES AT BASE") || strings.Contains(p.User, "RULES AT HEAD") {
		t.Fatal("rules are read at the base branch")
	}
	if !slices.Contains(f.gh.reads, ".github/pull_request_template.md@release") || slices.Contains(f.gh.reads, ".github/CODEOWNERS@release") {
		t.Fatalf("rule files come from the readiness evidence paths (guidelines and template only): %v", f.gh.reads)
	}
	if !strings.Contains(p.System, "Brazilian Portuguese") {
		t.Fatal("written in the reader's locale")
	}
	if n, _ := f.store.CountBriefUsage(context.Background(), ana.ID, t0.Add(-time.Hour)); n != 1 {
		t.Fatalf("usage = %d", n)
	}
	if !slices.Contains(f.events.types(), entity.EventBriefReady) {
		t.Fatalf("events %v", f.events.types())
	}
}

func TestBrief_SameOwnedFilesAndLocaleShareTheBriefForFree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); err != nil {
		t.Fatal(err)
	}
	view, err := f.uc.Generate(context.Background(), bruno, "acme/web", 5, "pt-BR", false)
	if err != nil || view.Brief == nil || view.Brief.Status != entity.BriefReady || view.Brief.CreatedBy != "ana" {
		t.Fatalf("bruno owns the same files: %+v %v", view.Brief, err)
	}
	got, _ := f.uc.Get(context.Background(), bruno, "acme/web", 5, "pt-BR")
	if got.Brief == nil || got.Brief.Body.Summary[0] != "Adds retries." {
		t.Fatal("Get serves the cached brief")
	}
	if f.model.calls() != 1 {
		t.Fatalf("a cache hit calls no provider, calls = %d", f.model.calls())
	}
	if n, _ := f.store.CountBriefUsage(context.Background(), bruno.ID, t0.Add(-time.Hour)); n != 0 {
		t.Fatal("a cache hit is free")
	}
	if got, _ := f.uc.Get(context.Background(), ana, "acme/web", 5, "en-US"); got.Brief != nil {
		t.Fatal("another locale is another brief")
	}
}

func TestBrief_RegenerateReplacesAndTheDailyLimitHolds(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	for i := range 3 {
		if _, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", i > 0); err != nil {
			t.Fatalf("generation %d: %v", i, err)
		}
	}
	if _, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", true); !errors.Is(err, entity.ErrBriefDailyLimit) {
		t.Fatalf("the fourth generation of the day is refused: %v", err)
	}
	if f.model.calls() != 3 {
		t.Fatalf("calls = %d", f.model.calls())
	}
	f.now = t0.Add(25 * time.Hour)
	if _, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", true); err != nil {
		t.Fatalf("the window moves: %v", err)
	}
}

func TestBrief_StaleAfterAPushOrANewReview(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", false); err != nil {
		t.Fatal(err)
	}
	f.w.reviews[50] = []entity.PullRequestReview{{PullRequestID: 50, ReviewerLogin: "carla", SubmittedAt: t0.Add(time.Minute)}}
	view, _ := f.uc.Get(ctx, ana, "acme/web", 5, "pt-BR")
	if view.Brief == nil || !view.Brief.Stale {
		t.Fatal("a review after the brief makes it stale")
	}
	f.w.reviews[50] = nil
	pr := f.w.prs["10#5"]
	pr.HeadSHA = "head2"
	f.w.prs["10#5"] = pr
	f.w.changed[50] = entity.PRChangedFiles{PullRequestID: 50, HeadSHA: "head2", Files: f.w.changed[50].Files}
	view, _ = f.uc.Get(ctx, ana, "acme/web", 5, "pt-BR")
	if view.Brief == nil || !view.Brief.Stale || view.Brief.HeadSHA != "head1" {
		t.Fatalf("the brief of the old head still shows, marked stale: %+v", view.Brief)
	}
}

func TestBrief_KeyRefusedFailsTheBriefAndMovesTheStatusAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.model.err = fmt.Errorf("%w: invalid x-api-key", entity.ErrBriefKeyRefused)
	_, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false)
	if !errors.Is(err, entity.ErrBriefKeyRefused) {
		t.Fatalf("err = %v", err)
	}
	view, _ := f.uc.Get(context.Background(), ana, "acme/web", 5, "pt-BR")
	if view.Brief == nil || view.Brief.Status != entity.BriefFailed || view.Brief.ErrorCode != "brief_key_refused" {
		t.Fatalf("failed brief: %+v", view.Brief)
	}
	st, _ := f.uc.Status(context.Background())
	if st.State != entity.BriefStateKeyRefused {
		t.Fatalf("status = %q", st.State)
	}
	if !slices.Contains(f.events.types(), entity.EventBriefStatusChanged) {
		t.Fatal("the move is announced")
	}
	if n, _ := f.store.CountBriefUsage(context.Background(), ana.ID, t0.Add(-time.Hour)); n != 0 {
		t.Fatal("a failure is not counted")
	}
}

func TestBrief_NoCreditsFailsTheBriefAndLeavesTheProviderReady(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if err := f.uc.ProbeIfDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.model.err = fmt.Errorf("%w: credit balance is too low", entity.ErrBriefNoCredits)
	if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrBriefNoCredits) {
		t.Fatalf("err = %v", err)
	}
	view, _ := f.uc.Get(context.Background(), ana, "acme/web", 5, "pt-BR")
	if view.Brief == nil || view.Brief.ErrorCode != "brief_no_credits" {
		t.Fatalf("failed brief: %+v", view.Brief)
	}
	// Credits can come back at any moment and no probe sees them: the next try goes through.
	f.model.err = nil
	if view, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); err != nil || view.Brief.Status != entity.BriefReady {
		t.Fatalf("after adding credits: %+v, %v", view.Brief, err)
	}
}

// Not parallel: it reads the default logger.
func TestBrief_AFailureIsLoggedWithTheProvidersWordsButNoCode(t *testing.T) {
	var out strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	defer slog.SetDefault(old)

	f := newFixture(t)
	f.model.err = fmt.Errorf("%w: credit balance is too low", entity.ErrBriefNoCredits)
	_, _ = f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false)
	for _, want := range []string{"credit balance is too low", "code=brief_no_credits", "provider=anthropic", "model=claude-sonnet-5-5", "host=api.anthropic.com"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the log misses %q: %s", want, out.String())
		}
	}

	// Some servers quote the request they refuse.
	out.Reset()
	f.gh.files[0].Patch = "+const secretAlgorithm = computeTheThing(42)"
	f.model.err = fmt.Errorf("%w: invalid input: 'const secretAlgorithm = computeTheThing(42)'", entity.ErrBriefProviderUnavailable)
	_, _ = f.uc.Generate(context.Background(), ana, "acme/web", 5, "en-US", false)
	if strings.Contains(out.String(), "secretAlgorithm") || !strings.Contains(out.String(), "code=brief_provider_unavailable") {
		t.Errorf("the log quotes the prompt, or says nothing: %s", out.String())
	}
}

func TestBrief_CancelReleasesTheClaimAndIsNotCounted(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.model.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", false)
		done <- err
	}()
	for f.model.calls() == 0 {
		time.Sleep(time.Millisecond)
	}
	// Another reader on any replica joins the running generation instead of starting another.
	view, err := f.uc.Generate(context.Background(), bruno, "acme/web", 5, "pt-BR", false)
	if err != nil || view.Brief == nil || view.Brief.Status != entity.BriefGenerating {
		t.Fatalf("join: %+v %v", view.Brief, err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if got, _ := f.uc.Get(context.Background(), ana, "acme/web", 5, "pt-BR"); got.Brief != nil {
		t.Fatalf("the claim is released: %+v", got.Brief)
	}
	if !slices.Contains(f.events.types(), entity.EventBriefReady) {
		t.Fatal("whoever waits on the run is told it ended")
	}
	if n, _ := f.store.CountBriefUsage(context.Background(), ana.ID, t0.Add(-time.Hour)); n != 0 {
		t.Fatal("a cancelled generation is not counted")
	}
	if f.model.calls() != 1 {
		t.Fatalf("calls = %d", f.model.calls())
	}
}

func TestBrief_AReleaseIsAnnouncedOnlyByTheRunThatHeldTheClaim(t *testing.T) {
	t.Parallel()
	for _, lost := range []bool{false, true} {
		f := newFixture(t)
		f.gh.err = entity.ErrGitHubUnavailable
		f.store.loseClaims = lost
		if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrGitHubUnavailable) {
			t.Fatalf("err = %v", err)
		}
		if told := slices.Contains(f.events.types(), entity.EventBriefReady); told == lost {
			t.Errorf("claim lost %v: announced %v", lost, told)
		}
	}
}

// "Gerar de novo" that ends without a brief (cancelled, refused by the provider, or its replica gone)
// leaves the reader the one there was.
func TestBrief_RegeneratingKeepsTheOldBriefUntilTheNewOneIsReady(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	first := func(t *testing.T) *fixture {
		t.Helper()
		f := newFixture(t)
		if _, err := f.uc.Generate(ctx, ana, "acme/web", 5, "pt-BR", false); err != nil {
			t.Fatal(err)
		}
		return f
	}
	kept := func(t *testing.T, f *fixture) {
		t.Helper()
		if v, err := f.uc.Get(ctx, ana, "acme/web", 5, "pt-BR"); err != nil || v.Brief == nil || v.Brief.Status != entity.BriefReady || v.Brief.CreatedBy != "ana" || v.Brief.ErrorCode != "" {
			t.Fatalf("the old brief is gone: %+v %v", v.Brief, err)
		}
	}
	t.Run("cancelled", func(t *testing.T) {
		f := first(t)
		f.model.block = make(chan struct{})
		c, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() {
			_, err := f.uc.Generate(c, bruno, "acme/web", 5, "pt-BR", true)
			done <- err
		}()
		for f.model.calls() < 2 {
			time.Sleep(time.Millisecond)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
		kept(t, f)
	})
	t.Run("provider failure", func(t *testing.T) {
		f := first(t)
		f.model.err = entity.ErrBriefProviderUnavailable
		if _, err := f.uc.Generate(ctx, bruno, "acme/web", 5, "pt-BR", true); !errors.Is(err, entity.ErrBriefProviderUnavailable) {
			t.Fatalf("the reader is told: %v", err)
		}
		kept(t, f)
	})
	t.Run("abandoned", func(t *testing.T) {
		f := first(t)
		for k, b := range f.store.briefs {
			b.Status, b.Kept, b.RunID, b.ClaimedAt = entity.BriefGenerating, true, "another-replica", t0.Add(-time.Hour)
			f.store.briefs[k] = b
		}
		kept(t, f)
		before := f.model.calls()
		if v, err := f.uc.Generate(ctx, bruno, "acme/web", 5, "pt-BR", false); err != nil || v.Brief.CreatedBy != "ana" || f.model.calls() != before {
			t.Fatalf("a brief there is costs nothing: %+v %v", v.Brief, err)
		}
		if v, err := f.uc.Generate(ctx, bruno, "acme/web", 5, "pt-BR", true); err != nil || v.Brief.CreatedBy != "bruno" || f.model.calls() != before+1 {
			t.Fatalf("\"Gerar de novo\" takes over: %+v %v", v.Brief, err)
		}
	})
}

// A slow provider call may still be running: taking its claim would pay for the brief twice. Past
// the longest call the replica is gone, and its claim is free.
func TestBrief_AClaimOutlivesTheLongestProviderCall(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		age    time.Duration
		calls  int
		status entity.BriefStatus
	}{{entity.BriefCallTimeout + 30*time.Second, 0, entity.BriefGenerating}, {entity.BriefCallTimeout + 2*time.Minute, 1, entity.BriefFailed}} {
		f := newFixture(t)
		// Learn the brief's key from a first brief, then leave it as a replica that went away would.
		if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); err != nil {
			t.Fatal(err)
		}
		before := f.model.calls()
		for k, b := range f.store.briefs {
			b.Status, b.RunID, b.ClaimedAt = entity.BriefGenerating, "another-replica", t0.Add(-c.age)
			f.store.briefs[k] = b
		}
		// An abandoned generation reads as a failure, so the drawer offers "Tentar de novo".
		if view, err := f.uc.Get(context.Background(), ana, "acme/web", 5, "pt-BR"); err != nil || view.Brief == nil || view.Brief.Status != c.status {
			t.Errorf("claim aged %v reads as %+v, %v; want %s", c.age, view.Brief, err, c.status)
		}
		if _, err := f.uc.Generate(context.Background(), ana, "acme/web", 5, "pt-BR", false); err != nil {
			t.Fatal(err)
		}
		if got := f.model.calls() - before; got != c.calls {
			t.Errorf("claim aged %v: %d provider calls, want %d", c.age, got, c.calls)
		}
	}
}

func TestBrief_RepositorySwitchIsIdempotentAndBlocksGeneration(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	if err := f.uc.SetRepositoryEnabled(ctx, 1, 10, false); err != nil {
		t.Fatal(err)
	}
	if err := f.uc.SetRepositoryEnabled(ctx, 1, 10, false); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.Join(f.events.types(), ","), entity.EventBriefDisabled); n != 1 {
		t.Fatalf("turning off twice is announced once, got %d", n)
	}
	view, _ := f.uc.Get(ctx, bruno, "acme/web", 5, "pt-BR")
	if !view.RepositoryDisabled || view.DisabledBy != "ana" {
		t.Fatalf("view %+v", view)
	}
	if _, err := f.uc.Generate(ctx, bruno, "acme/web", 5, "pt-BR", false); !errors.Is(err, entity.ErrBriefRepositoryDisabled) {
		t.Fatalf("err = %v", err)
	}
	setting, _ := f.uc.RepositorySetting(ctx, 2, 10)
	if setting.Enabled || setting.DisabledBy != "ana" || !setting.Available {
		t.Fatalf("setting %+v", setting)
	}
	if err := f.uc.SetRepositoryEnabled(ctx, 2, 10, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.events.types(), entity.EventBriefEnabled) {
		t.Fatal("turning back on is announced")
	}
	if err := f.uc.SetRepositoryEnabled(ctx, 9, 10, false); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("a non-follower: %v", err)
	}
}

func TestBrief_ProbeRunsOnOneReplicaWhenDueAndAnnouncesMoves(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	if err := f.uc.ProbeIfDue(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ := f.uc.Status(ctx)
	if st.State != entity.BriefStateReady || f.model.probes != 1 || !st.CheckedAt.Equal(t0) {
		t.Fatalf("status %+v probes %d", st, f.model.probes)
	}
	if !slices.Contains(f.events.types(), entity.EventBriefStatusChanged) {
		t.Fatal("unchecked -> ready is announced")
	}
	if err := f.uc.ProbeIfDue(ctx); err != nil {
		t.Fatal(err)
	}
	if f.model.probes != 1 {
		t.Fatal("no probe before the next check is due")
	}
	f.now = t0.Add(31 * time.Minute)
	f.model.probe = fmt.Errorf("%w: model gone", entity.ErrBriefModelNotFound)
	_ = f.uc.ProbeIfDue(ctx)
	if st, _ := f.uc.Status(ctx); st.State != entity.BriefStateModelNotFound {
		t.Fatalf("state = %q", st.State)
	}
}
