package httpadapter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	httpadapter "github.com/murilo/pr-follower/backend/internal/adapter/http"
	"github.com/murilo/pr-follower/backend/internal/adapter/persistence"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/server"
	"github.com/murilo/pr-follower/backend/internal/usecase/readiness"
)

// blockedTrees never answers until the test ends: a check that was claimed stays "checking", so
// the views these tests read do not race a check finishing in the background.
type blockedTrees struct{}

func (blockedTrees) ReadTree(ctx context.Context, _, _, _, _ string) (entity.RepositoryTree, error) {
	<-ctx.Done()
	return entity.RepositoryTree{}, context.Cause(ctx)
}

type unknownProtection struct{}

func (unknownProtection) ReadBranchProtection(context.Context, string, string, string, string) (entity.BranchProtection, error) {
	return entity.BranchProtection{}, nil
}

// readinessServer is the real router with the readiness use case wired on real stores (SQLite).
type readinessServer struct {
	testServer
	api   http.Handler
	store *persistence.ReadinessStore
}

func newReadinessServer(t *testing.T) readinessServer {
	t.Helper()
	ts := setupTestRouter(t)
	store := persistence.NewReadinessStore(ts.db)
	base, stop := context.WithCancel(context.Background())
	uc := readiness.New(base, readiness.Deps{
		Repos: ts.repos, Store: store, Reviews: store, Trees: blockedTrees{}, Protection: unknownProtection{},
		Tokens: ts.authUC, Followers: ts.repos, Follows: ts.repos, Users: ts.users, Events: ts.hub,
	})
	// Cleanups run last in, first out: stop the queue and wait for it to hand its claim back before
	// the database closes, so no background write hits a closed database.
	t.Cleanup(func() {
		stop()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			checks, err := store.ListReadinessChecks(context.Background(), []uint64{1, 2})
			busy := false
			for _, c := range checks {
				busy = busy || c.Status == entity.ReadinessCheckChecking
			}
			if err != nil || !busy {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
	handler := httpadapter.NewHandler(httpadapter.HandlerDeps{AuthUC: ts.authUC, ReadinessUC: uc})
	return readinessServer{testServer: ts, api: server.NewChiRouter(handler, "*"), store: store}
}

// call sends a request through the router that serves the readiness routes.
func (rs readinessServer) call(method, target string, session *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, nil)
	if session != nil {
		req.AddCookie(session)
	}
	rec := httptest.NewRecorder()
	rs.api.ServeHTTP(rec, req)
	return rec
}

// follow imports acme/web for the session's user and returns the repository's id.
func (rs readinessServer) follow(t *testing.T, session *http.Cookie) uint64 {
	t.Helper()
	if rec := rs.do(t, http.MethodPost, "/api/v1/repositories/import", `{"installation_id":20,"github_repo_id":900}`, session); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	repo, err := rs.repos.GetByGitHubRepoID(context.Background(), 900)
	if err != nil {
		t.Fatalf("read the imported repository: %v", err)
	}
	return repo.ID
}

func decodeMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(strings.NewReader(rec.Body.String())).Decode(&body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestReadiness_GetServesTheChecklistAsSnakeCaseJSON(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	session := rs.signIn(t)
	id := rs.follow(t, session)
	ctx := context.Background()
	if _, err := rs.store.SaveReadinessItems(ctx, id, []entity.ReadinessItem{
		{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: ".github/CODEOWNERS"},
		{Key: entity.ReadinessBranchProtection, State: entity.ReadinessMissing},
		{Key: entity.ReadinessCIWorkflows, State: entity.ReadinessUnknown},
		{Key: entity.ReadinessAgentGuidelines, State: entity.ReadinessUnknown},
	}); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	if _, err := rs.store.DismissReadinessItem(ctx, entity.ReadinessDismissal{
		RepositoryID: id, ItemKey: entity.ReadinessCIWorkflows, DismissedByLogin: "ana", DismissedAt: at,
	}); err != nil {
		t.Fatal(err)
	}

	rec := rs.call(http.MethodGet, "/api/v1/repositories/"+itoa(id)+"/readiness", session)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", rec.Code, rec.Body.String())
	}
	body := decodeMap(t, rec)
	// unknown is 1: the dismissed unknown item is left out of the ring.
	if body["repository_id"] != float64(id) || body["done"] != float64(1) || body["applicable"] != float64(2) ||
		body["unknown"] != float64(1) {
		t.Fatalf("unexpected counts: %s", rec.Body.String())
	}
	if body["status"] != "pending" { // never checked: the view queues one and says so
		t.Errorf("expected status pending, got %v", body["status"])
	}
	for _, absent := range []string{"error_code", "finished_at", "protection_checked_at"} {
		if _, ok := body[absent]; ok {
			t.Errorf("%s must be omitted while zero: %s", absent, rec.Body.String())
		}
	}
	items, _ := body["items"].([]any)
	if len(items) != len(service.ReadinessCatalog) {
		t.Fatalf("expected one item per catalog entry, got %d", len(items))
	}
	for i, def := range service.ReadinessCatalog {
		item := items[i].(map[string]any)
		if item["key"] != string(def.Key) {
			t.Fatalf("item %d: expected catalog order (%s), got %v", i, def.Key, item["key"])
		}
	}
	first := items[0].(map[string]any)
	if first["state"] != "done" || first["evidence_path"] != ".github/CODEOWNERS" || first["dismissal"] != nil {
		t.Errorf("unexpected done item: %v", first)
	}
	if _, ok := first["template"]; ok != (service.ReadinessCatalog[0].Template != "") {
		t.Errorf("template must appear exactly when the catalog has one: %v", first)
	}
	for _, raw := range items {
		item := raw.(map[string]any)
		if item["key"] == string(entity.ReadinessCIWorkflows) {
			d, _ := item["dismissal"].(map[string]any)
			if d["by_login"] != "ana" || d["at"] != "2026-12-13T10:00:00Z" || len(d) != 2 {
				t.Errorf("unexpected dismissal: %v", item["dismissal"])
			}
		}
	}
}

func itoa(id uint64) string { return strconv.FormatUint(id, 10) }

// errorCode reads the stable "code" of an error answer.
func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	code, _ := decodeMap(t, rec)["code"].(string)
	return code
}

func TestReadiness_RefusesBadIDsStrangersAndMissingSessions(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	octocat := rs.signIn(t)
	id := rs.follow(t, octocat)
	stranger := rs.signInAs(t, "other")
	base := "/api/v1/repositories/" + itoa(id) + "/readiness"

	for _, tc := range []struct {
		name, method, target string
		session              *http.Cookie
		status               int
		code                 string
	}{
		{"zero id", http.MethodGet, "/api/v1/repositories/0/readiness", octocat, http.StatusBadRequest, "invalid_input"},
		{"non numeric id", http.MethodGet, "/api/v1/repositories/abc/readiness", octocat, http.StatusBadRequest, "invalid_input"},
		{"negative id", http.MethodGet, "/api/v1/repositories/-1/readiness", octocat, http.StatusBadRequest, "invalid_input"},
		{"non follower", http.MethodGet, base, stranger, http.StatusNotFound, "not_found"},
		{"unknown repository", http.MethodGet, "/api/v1/repositories/999999/readiness", octocat, http.StatusNotFound, "not_found"},
		{"no session", http.MethodGet, base, nil, http.StatusUnauthorized, "unauthorized"},
	} {
		rec := rs.call(tc.method, tc.target, tc.session)
		if rec.Code != tc.status || errorCode(t, rec) != tc.code {
			t.Errorf("%s: expected %d %s, got %d %s", tc.name, tc.status, tc.code, rec.Code, rec.Body.String())
		}
	}
}

func TestReadiness_AnswersUnavailableWithoutTheUseCase(t *testing.T) {
	t.Parallel()
	ts := setupTestRouter(t)
	session := ts.signIn(t)
	router := server.NewChiRouter(httpadapter.NewHandler(httpadapter.HandlerDeps{AuthUC: ts.authUC}), "*")
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/repositories/1/readiness"},
		{http.MethodPut, "/api/v1/repositories/1/readiness/codeowners/dismissal"},
		{http.MethodDelete, "/api/v1/repositories/1/readiness/codeowners/dismissal"},
		{http.MethodPost, "/api/v1/repositories/1/readiness/check"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.AddCookie(session)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable || errorCode(t, rec) != "unavailable" {
			t.Errorf("%s %s: expected 503 unavailable, got %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

// timelineCount counts the signed-in user's timeline events of one type.
func (rs readinessServer) timelineCount(t *testing.T, session *http.Cookie, typ string) int {
	t.Helper()
	n := 0
	for _, ev := range workspaceTimeline(t, rs.testServer, session) {
		if ev.Type == typ {
			n++
		}
	}
	return n
}

// itemOf returns one row of a decoded view.
func itemOf(t *testing.T, view map[string]any, key string) map[string]any {
	t.Helper()
	items, _ := view["items"].([]any)
	for _, raw := range items {
		if item, _ := raw.(map[string]any); item["key"] == key {
			return item
		}
	}
	t.Fatalf("no item %q in %v", key, view)
	return nil
}

func TestReadiness_DismissAndRestoreAreIdempotentAndAnswerTheFreshView(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	session := rs.signIn(t)
	id := rs.follow(t, session)
	if _, err := rs.store.SaveReadinessItems(context.Background(), id, []entity.ReadinessItem{
		{Key: entity.ReadinessPRTemplate, State: entity.ReadinessMissing},
	}); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/repositories/" + itoa(id) + "/readiness/pr_template/dismissal"

	first := rs.call(http.MethodPut, path, session)
	if first.Code != http.StatusOK {
		t.Fatalf("PUT: expected 200, got %d %s", first.Code, first.Body.String())
	}
	view := decodeMap(t, first)
	dismissal, _ := itemOf(t, view, "pr_template")["dismissal"].(map[string]any)
	if dismissal["by_login"] != "octocat" || view["applicable"] != float64(0) {
		t.Fatalf("expected the dismissal by octocat out of the ring, got %s", first.Body.String())
	}
	again := rs.call(http.MethodPut, path, session)
	// The check status may move on between the two answers; the dismissal and the ring may not.
	repeated := decodeMap(t, again)
	if again.Code != http.StatusOK || !reflect.DeepEqual(itemOf(t, repeated, "pr_template"), itemOf(t, view, "pr_template")) ||
		repeated["applicable"] != view["applicable"] {
		t.Fatalf("a second PUT must answer the same dismissal: %d %s", again.Code, again.Body.String())
	}
	if n := rs.timelineCount(t, session, entity.EventReadinessItemDismiss); n != 1 {
		t.Fatalf("expected one dismissal on the timeline, got %d", n)
	}

	restored := rs.call(http.MethodDelete, path, session)
	if restored.Code != http.StatusOK {
		t.Fatalf("DELETE: expected 200, got %d %s", restored.Code, restored.Body.String())
	}
	view = decodeMap(t, restored)
	if itemOf(t, view, "pr_template")["dismissal"] != nil || view["applicable"] != float64(1) {
		t.Fatalf("expected the dismissal gone and the item back in the ring, got %s", restored.Body.String())
	}
	if again := rs.call(http.MethodDelete, path, session); again.Code != http.StatusOK ||
		itemOf(t, decodeMap(t, again), "pr_template")["dismissal"] != nil || decodeMap(t, again)["applicable"] != view["applicable"] {
		t.Fatalf("a second DELETE must answer the same state: %d %s", again.Code, again.Body.String())
	}
	if n := rs.timelineCount(t, session, entity.EventReadinessItemRestored); n != 1 {
		t.Fatalf("expected one restore on the timeline, got %d", n)
	}
}

func TestReadiness_DismissalRefusesUnknownItemsAndStrangers(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	octocat := rs.signIn(t)
	id := rs.follow(t, octocat)
	stranger := rs.signInAs(t, "other")
	base := "/api/v1/repositories/" + itoa(id) + "/readiness/"

	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for _, tc := range []struct {
			name, target string
			session      *http.Cookie
			status       int
			code         string
		}{
			{"unknown item", base + "nope/dismissal", octocat, http.StatusBadRequest, "invalid_input"},
			{"bad id", "/api/v1/repositories/abc/readiness/pr_template/dismissal", octocat, http.StatusBadRequest, "invalid_input"},
			{"non follower", base + "pr_template/dismissal", stranger, http.StatusNotFound, "not_found"},
			{"no session", base + "pr_template/dismissal", nil, http.StatusUnauthorized, "unauthorized"},
		} {
			rec := rs.call(method, tc.target, tc.session)
			if rec.Code != tc.status || errorCode(t, rec) != tc.code {
				t.Errorf("%s %s: expected %d %s, got %d %s", method, tc.name, tc.status, tc.code, rec.Code, rec.Body.String())
			}
		}
	}
	dismissals, err := rs.store.ListReadinessDismissals(context.Background(), []uint64{id})
	if err != nil || len(dismissals[id]) != 0 {
		t.Fatalf("a refused request must store nothing: %v %v", dismissals, err)
	}
}

func TestReadiness_CheckQueuesAndAnswersAcceptedWithTheView(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	octocat := rs.signIn(t)
	id := rs.follow(t, octocat)
	stranger := rs.signInAs(t, "other")
	path := "/api/v1/repositories/" + itoa(id) + "/readiness/check"

	if rec := rs.call(http.MethodPost, path, stranger); rec.Code != http.StatusNotFound || errorCode(t, rec) != "not_found" {
		t.Fatalf("non follower: expected 404 not_found, got %d %s", rec.Code, rec.Body.String())
	}
	if checks, err := rs.store.ListReadinessChecks(context.Background(), []uint64{id}); err != nil || len(checks) != 0 {
		t.Fatalf("a refused request must queue nothing: %v %v", checks, err)
	}
	if rec := rs.call(http.MethodPost, path, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no session: expected 401, got %d", rec.Code)
	}
	if rec := rs.call(http.MethodPost, "/api/v1/repositories/0/readiness/check", octocat); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: expected 400, got %d", rec.Code)
	}

	for i := range 2 { // asking again joins the check already queued or running
		rec := rs.call(http.MethodPost, path, octocat)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("call %d: expected 202, got %d %s", i, rec.Code, rec.Body.String())
		}
		view := decodeMap(t, rec)
		if status := view["status"]; (status != "pending" && status != "checking") || view["repository_id"] != float64(id) ||
			len(view["items"].([]any)) != len(service.ReadinessCatalog) {
			t.Fatalf("call %d: expected the fresh view of a queued check, got %s", i, rec.Body.String())
		}
	}
	checks, err := rs.store.ListReadinessChecks(context.Background(), []uint64{id})
	if err != nil || checks[id].TriggerLogin != "octocat" {
		t.Fatalf("expected the check credited to octocat, got %+v %v", checks[id], err)
	}
}

func TestReadiness_IdentityComesOnlyFromTheSession(t *testing.T) {
	t.Parallel()
	rs := newReadinessServer(t)
	octocat := rs.signIn(t)
	id := rs.follow(t, octocat)
	stranger := rs.signInAs(t, "other")
	base := "/api/v1/repositories/" + itoa(id) + "/readiness"

	send := func(method, target string, session *http.Cookie, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.AddCookie(session)
		for _, h := range []string{"X-User-ID", "X-User-Login", "X-Forwarded-User", "X-Actor"} {
			req.Header.Set(h, "octocat")
		}
		rec := httptest.NewRecorder()
		rs.api.ServeHTTP(rec, req)
		return rec
	}
	// The stranger claims to be octocat in every way the request offers: still a stranger.
	claim := `{"user_id":1,"login":"octocat","by_login":"octocat"}`
	for _, tc := range []struct{ method, target string }{
		{http.MethodGet, base + "?user_id=1&login=octocat"},
		{http.MethodPut, base + "/pr_template/dismissal?user_id=1&login=octocat"},
		{http.MethodDelete, base + "/pr_template/dismissal?user_id=1&login=octocat"},
		{http.MethodPost, base + "/check?user_id=1&login=octocat"},
	} {
		if rec := send(tc.method, tc.target, stranger, claim); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: a stranger claiming to be octocat must get 404, got %d %s", tc.method, tc.target, rec.Code, rec.Body.String())
		}
	}
	// And octocat cannot dismiss as somebody else: the dismissal is credited to the session's user.
	rec := send(http.MethodPut, base+"/pr_template/dismissal?login=hubot", octocat, `{"by_login":"hubot"}`)
	dismissal, _ := itemOf(t, decodeMap(t, rec), "pr_template")["dismissal"].(map[string]any)
	if rec.Code != http.StatusOK || dismissal["by_login"] != "octocat" {
		t.Fatalf("expected the dismissal credited to the session's user, got %d %s", rec.Code, rec.Body.String())
	}
}
