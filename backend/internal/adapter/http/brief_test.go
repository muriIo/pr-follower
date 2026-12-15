package httpadapter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httpadapter "github.com/murilo/pr-follower/backend/internal/adapter/http"
	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/server"
	"github.com/murilo/pr-follower/backend/internal/usecase/brief"
)

type briefModel struct {
	err   error
	calls int
}

func (m *briefModel) Brief(context.Context, entity.BriefPrompt) (entity.BriefText, error) {
	m.calls++
	return entity.BriefText{Text: `{"summary":["Cart totals change."],"questions":["Why?"]}`}, m.err
}

func (m *briefModel) Probe(context.Context) error { return nil }

type briefGitHub struct{}

func (briefGitHub) ListPullRequestFiles(context.Context, string, string, string, int) ([]entity.ChangedFile, error) {
	return []entity.ChangedFile{{Path: "src/cart.ts", Additions: 5, Patch: "+total"}}, nil
}

func (briefGitHub) ReadPullRequestConversation(context.Context, string, string, string, int) (entity.PullRequestConversation, error) {
	return entity.PullRequestConversation{Title: "feat: already open", BaseRef: "main"}, nil
}

func (briefGitHub) GetRepositoryFileAt(context.Context, string, string, string, string, string) ([]byte, error) {
	return nil, entity.ErrNotFound
}

type briefServer struct {
	testServer
	api   http.Handler
	model *briefModel
}

func newBriefServer(t *testing.T, state entity.BriefState) briefServer {
	t.Helper()
	ts := setupTestRouter(t)
	model := &briefModel{}
	store := persistence.NewBriefStore(ts.db)
	deps := brief.Deps{
		Settings: brief.Settings{Provider: "anthropic", Model: "claude-sonnet-5-5", Host: "api.anthropic.com", KeyHint: "…abcd",
			Fingerprint: "fp-" + t.Name(), State: state, DailyLimit: 1, MaxInputBytes: 200_000},
		Status: store, Store: store, Tokens: ts.authUC, Follows: ts.repos, Users: ts.users, PRs: ts.prs,
		ChangedFiles: ts.prs, Reviews: ts.prs, Readiness: persistence.NewReadinessStore(ts.db),
		Files: briefGitHub{}, Conversation: briefGitHub{}, RuleFiles: briefGitHub{}, Events: ts.hub, ReplicaID: "test",
	}
	if state == entity.BriefStateUnchecked {
		deps.Model = model
	}
	if state == entity.BriefStateOff {
		deps.Settings = brief.Settings{State: entity.BriefStateOff}
	}
	handler := httpadapter.NewHandler(httpadapter.HandlerDeps{AuthUC: ts.authUC, BriefUC: brief.New(deps)})
	return briefServer{testServer: ts, api: server.NewChiRouter(handler, "*"), model: model}
}

func (bs briefServer) call(method, target, body string, session *http.Cookie) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	if session != nil {
		req.AddCookie(session)
	}
	rec := httptest.NewRecorder()
	bs.api.ServeHTTP(rec, req)
	return rec
}

func importWeb(t *testing.T, ts testServer, session *http.Cookie) {
	t.Helper()
	if rec := ts.do(t, http.MethodPost, "/api/v1/repositories/import", `{"installation_id":20,"github_repo_id":900}`, session); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(rec.Body).Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func TestBrief_GenerateThenGetForAFollower(t *testing.T) {
	t.Parallel()
	bs := newBriefServer(t, entity.BriefStateUnchecked)
	session := bs.signIn(t)
	importWeb(t, bs.testServer, session)

	rec := bs.call(http.MethodGet, "/api/v1/repositories/acme/web/pulls/42/brief?locale=en-US", "", session)
	view := decode[brief.View](t, rec)
	if rec.Code != http.StatusOK || !view.Enabled || view.Brief != nil {
		t.Fatalf("before: %d %+v", rec.Code, view)
	}
	rec = bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{"locale":"en-US"}`, session)
	view = decode[brief.View](t, rec)
	if rec.Code != http.StatusOK || view.Brief == nil || view.Brief.Body.Summary[0] != "Cart totals change." || view.Brief.CreatedBy != "octocat" {
		t.Fatalf("generate: %d %+v", rec.Code, view.Brief)
	}
	rec = bs.call(http.MethodGet, "/api/v1/repositories/acme/web/pulls/42/brief?locale=en-US", "", session)
	if view = decode[brief.View](t, rec); view.Brief == nil || view.Brief.Status != entity.BriefReady {
		t.Fatalf("get: %+v", view)
	}
	// The daily limit is 1: a regeneration is refused with its code.
	rec = bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{"locale":"en-US","replace":true}`, session)
	if body := decode[map[string]string](t, rec); rec.Code != http.StatusTooManyRequests || body["code"] != "brief_daily_limit" {
		t.Fatalf("limit: %d %v", rec.Code, body)
	}
	for _, path := range []string{"/api/v1/repositories/acme/api/pulls/42/brief", "/api/v1/repositories/acme/web/pulls/99/brief"} {
		if rec := bs.call(http.MethodGet, path, "", session); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, rec.Code)
		}
	}
	if rec := bs.call(http.MethodGet, "/api/v1/repositories/acme/web/pulls/42/brief", "", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("without session: %d", rec.Code)
	}
}

func TestBrief_ProviderFailuresKeepTheirCode(t *testing.T) {
	t.Parallel()
	bs := newBriefServer(t, entity.BriefStateUnchecked)
	session := bs.signIn(t)
	importWeb(t, bs.testServer, session)
	at := time.Now().Add(time.Minute).UTC().Truncate(time.Second)
	bs.model.err = &entity.BriefRetryError{RetryAt: at, Detail: "overloaded"}
	rec := bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{}`, session)
	body := decode[map[string]string](t, rec)
	if rec.Code != http.StatusBadGateway || body["code"] != "brief_provider_unavailable" || body["retry_at"] != at.Format(time.RFC3339) {
		t.Fatalf("unavailable: %d %v", rec.Code, body)
	}
	bs.model.err = entity.ErrBriefNoCredits
	rec = bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{}`, session)
	if body := decode[map[string]string](t, rec); rec.Code != http.StatusBadGateway || body["code"] != "brief_no_credits" {
		t.Fatalf("no credits: %d %v", rec.Code, body)
	}
}

func TestBrief_StatusSaysWhatTheServerRunsWithoutTheKey(t *testing.T) {
	t.Parallel()
	bs := newBriefServer(t, entity.BriefStateUnchecked)
	session := bs.signIn(t)
	rec := bs.call(http.MethodGet, "/api/v1/brief/status", "", session)
	raw := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(raw, `"provider":"anthropic"`) || !strings.Contains(raw, `"host":"api.anthropic.com"`) ||
		!strings.Contains(raw, `"state":"unchecked"`) || strings.Contains(raw, "abcd") || strings.Contains(raw, "fp-") {
		t.Fatalf("status: %d %s", rec.Code, raw)
	}
	if rec := bs.call(http.MethodGet, "/api/v1/brief/status", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("without session: %d", rec.Code)
	}
}

func TestBrief_OffAnswersDisabled(t *testing.T) {
	t.Parallel()
	bs := newBriefServer(t, entity.BriefStateOff)
	session := bs.signIn(t)
	importWeb(t, bs.testServer, session)
	if view := decode[brief.View](t, bs.call(http.MethodGet, "/api/v1/repositories/acme/web/pulls/42/brief", "", session)); view.Enabled {
		t.Fatal("off: enabled false")
	}
	rec := bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{}`, session)
	if body := decode[map[string]string](t, rec); body["code"] != "brief_off" {
		t.Fatalf("off: %d %v", rec.Code, body)
	}
	if st := decode[map[string]any](t, bs.call(http.MethodGet, "/api/v1/brief/status", "", session)); st["state"] != "off" {
		t.Fatalf("status %v", st)
	}
}

func TestBrief_RepositorySwitchRedeliverIsQuiet(t *testing.T) {
	t.Parallel()
	bs := newBriefServer(t, entity.BriefStateUnchecked)
	session := bs.signIn(t)
	importWeb(t, bs.testServer, session)
	repo, err := bs.repos.GetByGitHubRepoID(context.Background(), 900)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/repositories/" + itoa(repo.ID) + "/brief-optout"
	for range 2 {
		if rec := bs.call(http.MethodPut, path, "", session); rec.Code != http.StatusNoContent {
			t.Fatalf("turn off: %d %s", rec.Code, rec.Body.String())
		}
	}
	setting := decode[brief.RepositorySetting](t, bs.call(http.MethodGet, path, "", session))
	if setting.Enabled || setting.DisabledBy != "octocat" || !setting.Available {
		t.Fatalf("setting %+v", setting)
	}
	rec := bs.call(http.MethodPost, "/api/v1/repositories/acme/web/pulls/42/brief", `{}`, session)
	if body := decode[map[string]string](t, rec); body["code"] != "brief_repository_disabled" {
		t.Fatalf("disabled: %d %v", rec.Code, body)
	}
	events, _ := bs.hub.Recent(context.Background(), []uint64{repo.ID}, 50)
	off := 0
	for _, ev := range events {
		if ev.Type == entity.EventBriefDisabled {
			off++
		}
	}
	if off != 1 {
		t.Fatalf("a repeated PUT is announced once, got %d", off)
	}
	if rec := bs.call(http.MethodDelete, path, "", session); rec.Code != http.StatusNoContent {
		t.Fatalf("turn on: %d", rec.Code)
	}
	if rec := bs.call(http.MethodPut, "/api/v1/repositories/999/brief-optout", "", session); rec.Code != http.StatusNotFound {
		t.Fatalf("not followed: %d", rec.Code)
	}
}
