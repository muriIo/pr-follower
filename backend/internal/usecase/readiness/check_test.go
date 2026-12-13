package readiness

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

// fullTree holds a file for every file-based item, so a check of it finds them done.
func fullTree(sha string) entity.RepositoryTree {
	return entity.RepositoryTree{SHA: sha, Paths: []string{
		".github/CODEOWNERS", ".github/workflows/ci.yml", "AGENTS.md", ".github/pull_request_template.md",
	}}
}

func runCheck(t *testing.T, h *harness, repoID uint64, trigger string) {
	t.Helper()
	if err := h.uc.RequestReadinessCheck(context.Background(), repoID, trigger); err != nil {
		t.Fatalf("RequestReadinessCheck() error: %v", err)
	}
	h.uc.wait()
}

func state(h *harness, repoID uint64, key entity.ReadinessItemKey) entity.ReadinessItem {
	return h.store.storedItems(repoID)[key]
}

func TestCheck_ReadsTheTreeEvaluatesStoresAndFinishesDone(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, Protected: true, HeadSHA: "head1"}
	h.reviews.activity[10] = entity.ReviewActivity{AnyReview: true, BotReview: true}

	runCheck(t, h, 10, "ana")

	if got := state(h, 10, entity.ReadinessCodeowners); got.State != entity.ReadinessDone || got.EvidencePath != ".github/CODEOWNERS" {
		t.Fatalf("codeowners should be done with its path: %+v", got)
	}
	if got := state(h, 10, entity.ReadinessBranchProtection).State; got != entity.ReadinessDone {
		t.Fatalf("branch protection should be done, got %s", got)
	}
	if got := state(h, 10, entity.ReadinessReviewBot).State; got != entity.ReadinessDone {
		t.Fatalf("review bot should be done, got %s", got)
	}
	if len(h.store.storedItems(10)) != len(service.ReadinessCatalog) {
		t.Fatalf("every catalog item is stored: %d", len(h.store.storedItems(10)))
	}
	c := h.store.check(10)
	if c.Status != entity.ReadinessCheckDone || c.CheckedSHA != "head1" || !c.ProtectionCheckedAt.Equal(t0) || !c.FinishedAt.Equal(t0) {
		t.Fatalf("unexpected finished check: %+v", c)
	}
	trees, prots := h.gh.reads()
	if len(trees) != 1 || trees[0] != "ghs_app:web@main" || len(prots) != 1 || prots[0] != "ghs_app:web@main" {
		t.Fatalf("the app token reads the default branch: trees=%v prots=%v", trees, prots)
	}
	if got := h.pub.statuses(10); !slices.Equal(got, []string{"pending", "checking", "done"}) {
		t.Fatalf("status events: %v", got)
	}
	if got := h.pub.ofType(entity.EventReadinessUpdated); len(got) != 1 || got[0].RepositoryName != "acme/web" {
		t.Fatalf("expected one updated event: %+v", got)
	}
	if want := t0.Add(-30 * 24 * time.Hour); len(h.reviews.since) != 1 || !h.reviews.since[0].Equal(want) {
		t.Fatalf("reviews are read over 30 days: %v", h.reviews.since)
	}
}

func TestCheck_FirstTimeItemsAreNeverAnnouncedOnTheTimeline(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, Protected: true, HeadSHA: "head1"}

	runCheck(t, h, 10, "ana")

	if got := h.pub.ofType(entity.EventReadinessItemDone); len(got) != 0 {
		t.Fatalf("first-time items are not announced: %+v", got)
	}
	if got := h.pub.ofType(entity.EventReadinessItemMissing); len(got) != 0 {
		t.Fatalf("first-time items are not announced: %+v", got)
	}
}

func TestCheck_AnnouncesOnlyMissingToDoneAndDoneToMissing(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedItems(10,
		entity.ReadinessItem{Key: entity.ReadinessAgentGuidelines, State: entity.ReadinessMissing},
		entity.ReadinessItem{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: ".github/CODEOWNERS"},
		entity.ReadinessItem{Key: entity.ReadinessCIWorkflows, State: entity.ReadinessUnknown},
		entity.ReadinessItem{Key: entity.ReadinessPRTemplate, State: entity.ReadinessNotApplicable},
	)
	h.gh.trees["web"] = entity.RepositoryTree{SHA: "t", Paths: []string{"AGENTS.md", ".github/workflows/ci.yml", ".github/pull_request_template.md"}}
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "head1"}

	runCheck(t, h, 10, "ana")

	done := h.pub.ofType(entity.EventReadinessItemDone)
	// agent_guidelines missing->done is announced; ci_workflows unknown->done and
	// pr_template not_applicable->done are not.
	if len(done) != 1 || done[0].Params["item"] != "agent_guidelines" || done[0].Params["path"] != "AGENTS.md" || done[0].ActorLogin != "ana" ||
		done[0].RepositoryID != 10 || done[0].RepositoryName != "acme/web" {
		t.Fatalf("expected only agent_guidelines announced, credited to the trigger: %+v", done)
	}
	missing := h.pub.ofType(entity.EventReadinessItemMissing)
	if len(missing) != 1 || missing[0].Params["item"] != "codeowners" {
		t.Fatalf("expected codeowners done->missing announced: %+v", missing)
	}
}

func TestCheck_UnchangedFindingsPublishNoUpdate(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, Protected: true, HeadSHA: "head1"}
	runCheck(t, h, 10, "ana")
	before := len(h.pub.ofType(entity.EventReadinessUpdated))

	runCheck(t, h, 10, "ana")

	if got := len(h.pub.ofType(entity.EventReadinessUpdated)); got != before {
		t.Fatalf("nothing changed, nothing announced: %d -> %d", before, got)
	}
}

func TestCheck_ReusesTheStoredFileItemsWhenTheBranchHeadIsUnchanged(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, Protected: false, HeadSHA: "head1"}
	runCheck(t, h, 10, "ana")
	// The team turned protection on and a bot reviewed; the files did not change.
	h.gh.protections["web"] = entity.BranchProtection{Known: true, Protected: true, HeadSHA: "head1"}
	h.reviews.activity[10] = entity.ReviewActivity{AnyReview: true, BotReview: true}
	h.gh.trees["web"] = entity.RepositoryTree{SHA: "other"} // would flip every file item to missing if read

	runCheck(t, h, 10, "")

	trees, _ := h.gh.reads()
	if len(trees) != 1 {
		t.Fatalf("the tree is read once: %v", trees)
	}
	if got := state(h, 10, entity.ReadinessCodeowners).State; got != entity.ReadinessDone {
		t.Fatalf("file items are kept, codeowners is %s", got)
	}
	if got := state(h, 10, entity.ReadinessBranchProtection).State; got != entity.ReadinessDone {
		t.Fatalf("protection is re-evaluated, got %s", got)
	}
	if got := state(h, 10, entity.ReadinessReviewBot).State; got != entity.ReadinessDone {
		t.Fatalf("review bot is re-evaluated, got %s", got)
	}
	if c := h.store.check(10); c.CheckedSHA != "head1" || c.Status != entity.ReadinessCheckDone {
		t.Fatalf("unexpected check: %+v", c)
	}
}

func TestCheck_ReadsTheTreeAgainWhenTheBranchMoved(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "head1"}
	runCheck(t, h, 10, "ana")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "head2"}
	h.gh.trees["web"] = entity.RepositoryTree{SHA: "tree2", Paths: []string{"AGENTS.md"}}

	runCheck(t, h, 10, "bia")

	trees, _ := h.gh.reads()
	if len(trees) != 2 {
		t.Fatalf("a moved head means a new tree read: %v", trees)
	}
	if got := state(h, 10, entity.ReadinessCodeowners).State; got != entity.ReadinessMissing {
		t.Fatalf("codeowners is gone, got %s", got)
	}
	if got := h.store.check(10).CheckedSHA; got != "head2" {
		t.Fatalf("checked sha follows the head: %s", got)
	}
}

func TestCheck_WithoutAHeadReadsTheTreeAndRecordsItsSHA(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: false}
	runCheck(t, h, 10, "ana")
	runCheck(t, h, 10, "ana")

	trees, _ := h.gh.reads()
	if len(trees) != 2 {
		t.Fatalf("an unknown head never lets the tree be reused: %v", trees)
	}
	if got := h.store.check(10).CheckedSHA; got != "tree1" {
		t.Fatalf("falls back to the tree's sha: %q", got)
	}
	if got := state(h, 10, entity.ReadinessBranchProtection).State; got != entity.ReadinessUnknown {
		t.Fatalf("unknown protection is stored as unknown: %s", got)
	}
}

func TestCheck_AFailureFinishesFailedWithTheSPAErrorCode(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err  error
		code string
	}{
		{fmt.Errorf("%w: boom", entity.ErrGitHubUnavailable), "github_unavailable"},
		{fmt.Errorf("%w: repo gone", entity.ErrNotFound), "not_found"},
		{context.DeadlineExceeded, "internal"},
		{errors.New("surprise"), "internal"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			h := newHarness(repoWeb)
			h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}
			h.gh.treeErr["web"] = tc.err

			runCheck(t, h, 10, "ana")

			c := h.store.check(10)
			if c.Status != entity.ReadinessCheckFailed || c.ErrorCode != tc.code {
				t.Fatalf("expected failed/%s, got %+v", tc.code, c)
			}
			if got := h.pub.statuses(10); got[len(got)-1] != "failed" {
				t.Fatalf("the final status is announced: %v", got)
			}
			if len(h.store.storedItems(10)) != 0 {
				t.Fatal("a failed check stores nothing")
			}
		})
	}
}

func TestCheck_FallsBackToAFollowersTokenWhenTheAppCannotRead(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.denyToken["ghs_app"] = fmt.Errorf("%w: app has no access", entity.ErrForbidden)
	h.gh.trees["web"] = fullTree("tree1")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}

	runCheck(t, h, 10, "ana")

	if c := h.store.check(10); c.Status != entity.ReadinessCheckDone {
		t.Fatalf("the follower's token should have worked: %+v", c)
	}
	_, prots := h.gh.reads()
	if len(prots) != 2 || prots[0] != "ghs_app:web@main" || prots[1] != "ghu_1:web@main" {
		t.Fatalf("app first, then the first follower: %v", prots)
	}
}

func TestCheck_FailsForbiddenWhenNobodyCanRead(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.gh.denyToken["ghs_app"] = entity.ErrUnauthorized
	h.gh.denyToken["ghu_1"] = entity.ErrForbidden
	h.gh.denyToken["ghu_2"] = entity.ErrUnauthorized

	runCheck(t, h, 10, "ana")

	if c := h.store.check(10); c.Status != entity.ReadinessCheckFailed || c.ErrorCode != "forbidden" {
		t.Fatalf("expected failed/forbidden: %+v", c)
	}
}

func TestCheck_ASignedOutFollowerIsSkipped(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.uc.d.App = nil
	h.uc.d.Tokens = fakeTokens{broken: map[uint64]error{1: entity.ErrGitHubTokenExpired}}
	h.gh.trees["web"] = fullTree("t")
	h.gh.protections["web"] = entity.BranchProtection{Known: true, HeadSHA: "h"}

	runCheck(t, h, 10, "")

	_, prots := h.gh.reads()
	if len(prots) != 1 || prots[0] != "ghu_2:web@main" {
		t.Fatalf("the second follower reads: %v", prots)
	}
}

func TestCheck_ARepositoryThatVanishedFailsAsNotFound(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 99, Status: entity.ReadinessCheckPending})

	h.uc.kick()
	h.uc.wait()

	if c := h.store.check(99); c.Status != entity.ReadinessCheckFailed || c.ErrorCode != "not_found" {
		t.Fatalf("expected failed/not_found: %+v", c)
	}
}
