package readiness

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
)

var t0 = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// fakeStore is an in-memory ReadinessStore with the semantics the port documents.
type fakeStore struct {
	mu        sync.Mutex
	now       func() time.Time
	items     map[uint64]map[entity.ReadinessItemKey]entity.ReadinessItem
	dismissed map[uint64]map[entity.ReadinessItemKey]entity.ReadinessDismissal
	checks    map[uint64]entity.ReadinessCheck
	calls     map[string]int
	finished  []entity.ReadinessCheck // every FinishReadinessCheck argument, in order
	// enqueueGate, when set, holds every EnqueueReadinessCheck until it is closed.
	enqueueGate chan struct{}
}

func newFakeStore(now func() time.Time) *fakeStore {
	return &fakeStore{
		now:       now,
		items:     map[uint64]map[entity.ReadinessItemKey]entity.ReadinessItem{},
		dismissed: map[uint64]map[entity.ReadinessItemKey]entity.ReadinessDismissal{},
		checks:    map[uint64]entity.ReadinessCheck{},
		calls:     map[string]int{},
	}
}

func (s *fakeStore) count(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[name]
}

func (s *fakeStore) check(id uint64) entity.ReadinessCheck {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checks[id]
}

func (s *fakeStore) seedItems(id uint64, items ...entity.ReadinessItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[entity.ReadinessItemKey]entity.ReadinessItem{}
	for _, it := range items {
		m[it.Key] = it
	}
	s.items[id] = m
}

func (s *fakeStore) seedCheck(c entity.ReadinessCheck) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checks[c.RepositoryID] = c
}

func (s *fakeStore) storedItems(id uint64) map[entity.ReadinessItemKey]entity.ReadinessItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.items[id]
}

func (s *fakeStore) SaveReadinessItems(_ context.Context, id uint64, items []entity.ReadinessItem) ([]entity.ReadinessChange, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["save"]++
	if s.items[id] == nil {
		s.items[id] = map[entity.ReadinessItemKey]entity.ReadinessItem{}
	}
	var changes []entity.ReadinessChange
	for _, it := range items {
		old, had := s.items[id][it.Key]
		if had && old.State == it.State && old.EvidencePath == it.EvidencePath {
			continue
		}
		ch := entity.ReadinessChange{Key: it.Key, To: it.State, EvidencePath: it.EvidencePath}
		if had {
			ch.From = old.State
		}
		changes = append(changes, ch)
		s.items[id][it.Key] = it
	}
	return changes, nil
}

func (s *fakeStore) ListReadinessItems(_ context.Context, ids []uint64) (map[uint64][]entity.ReadinessItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["listItems"]++
	out := map[uint64][]entity.ReadinessItem{}
	for _, id := range ids {
		for _, it := range s.items[id] {
			out[id] = append(out[id], it)
		}
	}
	return out, nil
}

func (s *fakeStore) DismissReadinessItem(_ context.Context, d entity.ReadinessDismissal) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dismissed[d.RepositoryID] == nil {
		s.dismissed[d.RepositoryID] = map[entity.ReadinessItemKey]entity.ReadinessDismissal{}
	}
	if _, ok := s.dismissed[d.RepositoryID][d.ItemKey]; ok {
		return false, nil
	}
	s.dismissed[d.RepositoryID][d.ItemKey] = d
	return true, nil
}

func (s *fakeStore) RestoreReadinessItem(_ context.Context, id uint64, key entity.ReadinessItemKey) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.dismissed[id][key]
	delete(s.dismissed[id], key)
	return ok, nil
}

func (s *fakeStore) ListReadinessDismissals(_ context.Context, ids []uint64) (map[uint64][]entity.ReadinessDismissal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["listDismissals"]++
	out := map[uint64][]entity.ReadinessDismissal{}
	for _, id := range ids {
		for _, d := range s.dismissed[id] {
			out[id] = append(out[id], d)
		}
	}
	return out, nil
}

func (s *fakeStore) EnqueueReadinessCheck(_ context.Context, id uint64, trigger string, staleBefore time.Time) (bool, error) {
	if s.enqueueGate != nil {
		<-s.enqueueGate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["enqueue"]++
	c, ok := s.checks[id]
	changed := true
	switch {
	case ok && c.Status == entity.ReadinessCheckPending:
		changed = false
	case ok && c.Status == entity.ReadinessCheckChecking && !c.ClaimedAt.Before(staleBefore):
		return false, nil
	default:
		c.Status = entity.ReadinessCheckPending
	}
	c.RepositoryID = id
	if trigger != "" {
		c.TriggerLogin = trigger
	}
	s.checks[id] = c
	return changed, nil
}

func (s *fakeStore) EnqueueMissingReadinessChecks(_ context.Context, ids []uint64) ([]uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["enqueueMissing"]++
	var queued []uint64
	for _, id := range ids {
		if _, ok := s.checks[id]; !ok {
			s.checks[id] = entity.ReadinessCheck{RepositoryID: id, Status: entity.ReadinessCheckPending}
			queued = append(queued, id)
		}
	}
	return queued, nil
}

func (s *fakeStore) ClaimReadinessChecks(_ context.Context, limit int, now, staleBefore time.Time) ([]entity.ReadinessCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["claim"]++
	ids := make([]uint64, 0, len(s.checks))
	for id := range s.checks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var out []entity.ReadinessCheck
	for _, id := range ids {
		c := s.checks[id]
		claimable := c.Status == entity.ReadinessCheckPending ||
			(c.Status == entity.ReadinessCheckChecking && c.ClaimedAt.Before(staleBefore))
		if !claimable || len(out) == limit {
			continue
		}
		c.Status, c.ClaimedAt, c.Attempts = entity.ReadinessCheckChecking, now, c.Attempts+1
		s.checks[id] = c
		out = append(out, c)
	}
	return out, nil
}

func (s *fakeStore) FinishReadinessCheck(_ context.Context, check entity.ReadinessCheck, claimedAt time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["finish"]++
	s.finished = append(s.finished, check)
	c, ok := s.checks[check.RepositoryID]
	if !ok || c.Status != entity.ReadinessCheckChecking || !c.ClaimedAt.Equal(claimedAt) {
		return false, nil
	}
	c.Status, c.CheckedSHA, c.ErrorCode = check.Status, check.CheckedSHA, check.ErrorCode
	c.ProtectionCheckedAt, c.FinishedAt = check.ProtectionCheckedAt, check.FinishedAt
	s.checks[check.RepositoryID] = c
	return true, nil
}

func (s *fakeStore) ListReadinessChecks(_ context.Context, ids []uint64) (map[uint64]entity.ReadinessCheck, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls["listChecks"]++
	out := map[uint64]entity.ReadinessCheck{}
	for _, id := range ids {
		if c, ok := s.checks[id]; ok {
			out[id] = c
		}
	}
	return out, nil
}

// fakeRepos serves repositories by id; the rest of the port is never used.
type fakeRepos struct {
	port.RepositoryRepository
	byID map[uint64]entity.Repository
}

func (f fakeRepos) GetByID(_ context.Context, id uint64) (*entity.Repository, error) {
	r, ok := f.byID[id]
	if !ok {
		return nil, entity.ErrNotFound
	}
	return &r, nil
}

type fakeUsers struct {
	port.UserRepository
	byID map[uint64]entity.User
}

func (f fakeUsers) GetByID(_ context.Context, id uint64) (*entity.User, error) {
	u, ok := f.byID[id]
	if !ok {
		return nil, entity.ErrNotFound
	}
	return &u, nil
}

type fakeFollowChecker struct{ follows map[[2]uint64]bool }

func (f fakeFollowChecker) IsFollowing(_ context.Context, u, r uint64) (bool, error) {
	return f.follows[[2]uint64{u, r}], nil
}

type fakeFollowers struct{ ids []uint64 }

func (f fakeFollowers) ListFollowerIDs(context.Context, uint64) ([]uint64, error) { return f.ids, nil }

type fakeTokens struct{ broken map[uint64]error }

func (f fakeTokens) AccessToken(_ context.Context, id uint64) (string, error) {
	if err := f.broken[id]; err != nil {
		return "", err
	}
	return "ghu_" + string(rune('0'+id)), nil
}

type fakeApp struct{ err error }

func (f fakeApp) InstallationToken(context.Context, int64) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	return "ghs_app", nil
}

// fakeGitHub plays the tree and protection reads: a per-repository script, keyed by repo name.
type fakeGitHub struct {
	mu          sync.Mutex
	trees       map[string]entity.RepositoryTree
	protections map[string]entity.BranchProtection
	treeErr     map[string]error  // by repo name
	protErr     map[string]error  // by repo name
	denyToken   map[string]error  // token -> error on every read
	treeReads   []string          // "token:name@ref"
	protReads   []string          // "token:name@branch"
	onProtect   func(name string) // hook run inside a protection read
}

func (g *fakeGitHub) ReadTree(_ context.Context, token, _, name, ref string) (entity.RepositoryTree, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.treeReads = append(g.treeReads, token+":"+name+"@"+ref)
	if err := g.denyToken[token]; err != nil {
		return entity.RepositoryTree{}, err
	}
	if err := g.treeErr[name]; err != nil {
		return entity.RepositoryTree{}, err
	}
	return g.trees[name], nil
}

func (g *fakeGitHub) ReadBranchProtection(_ context.Context, token, _, name, branch string) (entity.BranchProtection, error) {
	g.mu.Lock()
	hook := g.onProtect
	g.protReads = append(g.protReads, token+":"+name+"@"+branch)
	err, deny := g.protErr[name], g.denyToken[token]
	prot := g.protections[name]
	g.mu.Unlock()
	if hook != nil {
		hook(name)
	}
	if deny != nil {
		return entity.BranchProtection{}, deny
	}
	if err != nil {
		return entity.BranchProtection{}, err
	}
	return prot, nil
}

func (g *fakeGitHub) reads() (trees, prots []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.treeReads), slices.Clone(g.protReads)
}

type fakeReviews struct {
	mu       sync.Mutex
	activity map[uint64]entity.ReviewActivity
	since    []time.Time
	calls    int
}

func (f *fakeReviews) ReviewActivitySince(_ context.Context, ids []uint64, since time.Time) (map[uint64]entity.ReviewActivity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.since = append(f.since, since)
	out := map[uint64]entity.ReviewActivity{}
	for _, id := range ids {
		out[id] = f.activity[id]
	}
	return out, nil
}

type fakePub struct {
	mu     sync.Mutex
	events []entity.ActivityEvent
}

func (f *fakePub) Publish(_ context.Context, ev entity.ActivityEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
	return nil
}

func (f *fakePub) all() []entity.ActivityEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.events)
}

// ofType returns the events of one type, in publish order.
func (f *fakePub) ofType(typ string) []entity.ActivityEvent {
	var out []entity.ActivityEvent
	for _, ev := range f.all() {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// statuses lists the status params of one repository's status events, in order.
func (f *fakePub) statuses(repoID uint64) []string {
	var out []string
	for _, ev := range f.ofType(entity.EventReadinessStatus) {
		if ev.RepositoryID == repoID {
			out = append(out, ev.Params["status"])
		}
	}
	return out
}

// timer records the kicks scheduled for a rate limit's reset instead of waiting for them.
type timer struct {
	mu      sync.Mutex
	delays  []time.Duration
	pending []func()
}

func (t *timer) after(d time.Duration, f func()) func() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.delays = append(t.delays, d)
	t.pending = append(t.pending, f)
	return func() bool { return true }
}

func (t *timer) fire() {
	t.mu.Lock()
	fs := t.pending
	t.pending = nil
	t.mu.Unlock()
	for _, f := range fs {
		f()
	}
}

func (t *timer) scheduled() []time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.delays)
}

type harness struct {
	uc      *UseCase
	store   *fakeStore
	gh      *fakeGitHub
	reviews *fakeReviews
	pub     *fakePub
	timer   *timer
	now     time.Time
	cancel  context.CancelFunc // stops the use case's base context (a shutdown)
}

var (
	repoWeb = entity.Repository{ID: 10, Owner: "acme", Name: "web", FullName: "acme/web", InstallationID: 555, DefaultBranch: "main"}
	repoAPI = entity.Repository{ID: 11, Owner: "acme", Name: "api", FullName: "acme/api", InstallationID: 555, DefaultBranch: "trunk"}
)

func newHarness(repos ...entity.Repository) *harness {
	return newHarnessWith(nil, repos...)
}

func newHarnessWith(opts []Option, repos ...entity.Repository) *harness {
	base, cancel := context.WithCancel(context.Background())
	h := &harness{cancel: cancel, now: t0, pub: &fakePub{}, timer: &timer{}, reviews: &fakeReviews{activity: map[uint64]entity.ReviewActivity{}}}
	h.store = newFakeStore(func() time.Time { return h.now })
	h.gh = &fakeGitHub{
		trees: map[string]entity.RepositoryTree{}, protections: map[string]entity.BranchProtection{},
		treeErr: map[string]error{}, protErr: map[string]error{}, denyToken: map[string]error{},
	}
	byID := map[uint64]entity.Repository{}
	for _, r := range repos {
		byID[r.ID] = r
	}
	h.uc = New(base, Deps{
		Repos: fakeRepos{byID: byID}, Store: h.store, Reviews: h.reviews, Trees: h.gh, Protection: h.gh,
		App: fakeApp{}, Tokens: fakeTokens{broken: map[uint64]error{}}, Followers: fakeFollowers{ids: []uint64{1, 2}},
		Follows: fakeFollowChecker{follows: map[[2]uint64]bool{{1, 10}: true, {1, 11}: true}},
		Users:   fakeUsers{byID: map[uint64]entity.User{1: {ID: 1, Login: "ana"}}},
		Events:  h.pub,
	}, append([]Option{withClock(func() time.Time { return h.now }), withAfter(h.timer.after)}, opts...)...)
	return h
}
