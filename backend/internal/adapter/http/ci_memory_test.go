package httpadapter_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// A check on one PR teaches the repository it has CI; another PR of it, whose CI has not reported
// yet, then cannot be approved or merged (409 checks_expected) unless the user asks not to wait.
func TestCIMemory_APRWhoseCIHasNotStartedWaitsUnlessTheUserChoosesNotTo(t *testing.T) {
	t.Parallel()
	ts := setupTestRouter(t)
	session := ts.signIn(t)
	if rec := ts.do(t, http.MethodPost, "/api/v1/repositories/import", `{"installation_id":20,"github_repo_id":901}`, session); rec.Code != http.StatusOK {
		t.Fatalf("import: %d %s", rec.Code, rec.Body.String())
	}
	opened := func(number int) string {
		return fmt.Sprintf(`{"action":"opened","number":%d,"pull_request":{"id":%d,"number":%d,"title":"feat: x","state":"open",`+
			`"user":{"login":"bianca-dev"},"head":{"sha":"h-%d"},"base":{"ref":"main"}},"repository":{"id":901}}`, number, 1000+number, number, number)
	}
	for _, n := range []int{11, 12} {
		if rec := ts.postWebhook(t, "pull_request", opened(n)); rec.Code != http.StatusAccepted {
			t.Fatalf("pull_request %d: %d %s", n, rec.Code, rec.Body.String())
		}
	}
	if repo, _ := seatPR(t, ts, session, "acme/api", 12); repo.CIPresence != entity.CIPresenceUnknown {
		t.Fatalf("nothing reported yet: presence = %q", repo.CIPresence)
	}

	run := `{"action":"created","check_run":{"id":777,"name":"jenkins","head_sha":"h-11","status":"queued"},"repository":{"id":901}}`
	if rec := ts.postWebhook(t, "check_run", run); rec.Code != http.StatusAccepted {
		t.Fatalf("check_run: %d %s", rec.Code, rec.Body.String())
	}
	repo, pr := seatPR(t, ts, session, "acme/api", 12)
	if repo.CIPresence != entity.CIPresencePresent {
		t.Fatalf("the workspace carries what was learned: presence = %q", repo.CIPresence)
	}

	id := fmt.Sprint(pr.ID)
	for _, action := range []struct{ path, body, skip string }{
		{"/approve", `{"body":"LGTM"}`, `{"body":"LGTM","without_waiting_for_ci":true}`},
		{"/merge", `{"method":"squash"}`, `{"method":"squash","without_waiting_for_ci":true}`},
	} {
		rec := ts.do(t, http.MethodPost, "/api/v1/prs/"+id+action.path, action.body, session)
		var body map[string]string
		_ = json.NewDecoder(rec.Body).Decode(&body)
		if rec.Code != http.StatusConflict || body["code"] != "checks_expected" {
			t.Fatalf("%s: want 409 checks_expected, got %d %v", action.path, rec.Code, body)
		}
		if rec := ts.do(t, http.MethodPost, "/api/v1/prs/"+id+action.path, action.skip, session); rec.Code != http.StatusOK {
			t.Fatalf("%s without waiting: want 200, got %d %s", action.path, rec.Code, rec.Body.String())
		}
	}
}
