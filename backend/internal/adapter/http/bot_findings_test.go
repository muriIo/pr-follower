package httpadapter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	httpadapter "github.com/murilo/pr-follower/backend/internal/adapter/http"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/server"
	"github.com/murilo/pr-follower/backend/internal/usecase/botfindings"
)

type fakeReviewThreads struct {
	list entity.ReviewThreadList
	err  error
}

func (f fakeReviewThreads) ListReviewThreads(_ context.Context, _, owner, name string, number int) (entity.ReviewThreadList, error) {
	if owner != "acme" || name != "web" || number != 7 {
		return entity.ReviewThreadList{}, entity.ErrNotFound
	}
	return f.list, f.err
}

func botFindingsRouter(ts testServer, threads fakeReviewThreads, enabled bool) http.Handler {
	deps := httpadapter.HandlerDeps{AuthUC: ts.authUC}
	if enabled {
		deps.BotFindingsUC = botfindings.NewUseCase(ts.authUC, threads, ts.repos)
	}
	return server.NewChiRouter(httpadapter.NewHandler(deps), "*")
}

func serve(router http.Handler, target string, session *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if session != nil {
		req.AddCookie(session)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestBotFindings_ListsTheBotsFindingsForAFollower(t *testing.T) {
	t.Parallel()
	ts := setupTestRouter(t)
	session := ts.signIn(t)
	if rec := ts.do(t, http.MethodPost, "/api/v1/repositories/import", `{"installation_id":20,"github_repo_id":900}`, session); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	router := botFindingsRouter(ts, fakeReviewThreads{list: entity.ReviewThreadList{Total: 2, Threads: []entity.ReviewThread{
		{AuthorLogin: "coderabbitai", AuthorType: "Bot", Body: "_⚠️ Potential issue_\n\n**Guard the map.**", Path: "src/app.ts", Line: 3, CommentCount: 2},
		{AuthorLogin: "bia", AuthorType: "User", Body: "Hmm.", Path: "src/app.ts", Line: 5, CommentCount: 1},
	}}}, true)

	rec := serve(router, "/api/v1/repositories/acme/web/pulls/7/bot-findings", session)
	var body struct {
		Enabled  bool                `json:"enabled"`
		Findings []entity.BotFinding `json:"findings"`
		Total    int                 `json:"threads_total"`
	}
	if rec.Code != http.StatusOK || json.NewDecoder(rec.Body).Decode(&body) != nil {
		t.Fatalf("bot findings: %d %s", rec.Code, rec.Body.String())
	}
	// acme/web's CODEOWNERS ("* @octocat") makes octocat the owner of every file.
	if !body.Enabled || body.Total != 2 || len(body.Findings) != 1 || body.Findings[0].Summary != "Guard the map." ||
		body.Findings[0].Severity != entity.FindingSeverityMedium || !body.Findings[0].Owned || body.Findings[0].Replies != 1 {
		t.Fatalf("unexpected body: %+v", body)
	}

	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/v1/repositories/acme/api/pulls/7/bot-findings", http.StatusNotFound},  // not followed
		{"/api/v1/repositories/acme/web/pulls/99/bot-findings", http.StatusNotFound}, // unknown PR
		{"/api/v1/repositories/acme/web/pulls/abc/bot-findings", http.StatusBadRequest},
	} {
		if rec := serve(router, tc.path, session); rec.Code != tc.want {
			t.Errorf("%s: expected %d, got %d", tc.path, tc.want, rec.Code)
		}
	}
	if rec := serve(router, "/api/v1/repositories/acme/web/pulls/7/bot-findings", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("without session: expected 401, got %d", rec.Code)
	}
}

func TestBotFindings_GitHubFailuresKeepTheirCode(t *testing.T) {
	t.Parallel()
	ts := setupTestRouter(t)
	session := ts.signIn(t)
	if rec := ts.do(t, http.MethodPost, "/api/v1/repositories/import", `{"installation_id":20,"github_repo_id":900}`, session); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	router := botFindingsRouter(ts, fakeReviewThreads{err: &entity.RateLimitedError{}}, true)
	rec := serve(router, "/api/v1/repositories/acme/web/pulls/7/bot-findings", session)
	var body struct {
		Code string `json:"code"`
	}
	if rec.Code != http.StatusTooManyRequests || json.NewDecoder(rec.Body).Decode(&body) != nil || body.Code != "rate_limited" {
		t.Fatalf("rate limited: %d %s", rec.Code, rec.Body.String())
	}
}

func TestBotFindings_SwitchedOffAnswersDisabledWithoutCallingGitHub(t *testing.T) {
	t.Parallel()
	ts := setupTestRouter(t)
	session := ts.signIn(t)
	rec := serve(botFindingsRouter(ts, fakeReviewThreads{}, false), "/api/v1/repositories/acme/web/pulls/7/bot-findings", session)
	if rec.Code != http.StatusOK || rec.Body.String() != "{\"enabled\":false,\"findings\":[]}\n" {
		t.Fatalf("switched off: %d %q", rec.Code, rec.Body.String())
	}
}
