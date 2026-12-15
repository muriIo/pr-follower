package readiness

import (
	"context"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// seedChecked stores a finished check and eight item states: three done, two missing, one
// unknown, one not applicable, and review_bot stored as missing.
func seedChecked(h *harness, id uint64) {
	h.store.seedItems(id,
		entity.ReadinessItem{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone, EvidencePath: "CODEOWNERS"},
		entity.ReadinessItem{Key: entity.ReadinessBranchProtection, State: entity.ReadinessDone},
		entity.ReadinessItem{Key: entity.ReadinessCIWorkflows, State: entity.ReadinessMissing},
		entity.ReadinessItem{Key: entity.ReadinessAgentGuidelines, State: entity.ReadinessMissing},
		entity.ReadinessItem{Key: entity.ReadinessReviewBot, State: entity.ReadinessMissing},
		entity.ReadinessItem{Key: entity.ReadinessPRTemplate, State: entity.ReadinessDone, EvidencePath: ".github/pull_request_template.md"},
		entity.ReadinessItem{Key: entity.ReadinessDependabotConfig, State: entity.ReadinessNotApplicable},
		entity.ReadinessItem{Key: entity.ReadinessLinterConfig, State: entity.ReadinessUnknown},
	)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: id, Status: entity.ReadinessCheckDone, ProtectionCheckedAt: t0})
}

func TestReadinessSummaries_CountsTheStoredItemsWithTheReviewBotEvaluatedFresh(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb, repoAPI)
	seedChecked(h, 10)
	h.reviews.activity[10] = entity.ReviewActivity{AnyReview: true, BotReview: true}
	if _, err := h.store.DismissReadinessItem(context.Background(), entity.ReadinessDismissal{RepositoryID: 10, ItemKey: entity.ReadinessCIWorkflows}); err != nil {
		t.Fatal(err)
	}

	got, err := h.uc.ReadinessSummaries(context.Background(), []uint64{10, 11})
	if err != nil {
		t.Fatalf("ReadinessSummaries() error: %v", err)
	}
	if _, ok := got[11]; ok {
		t.Fatal("a repository never checked is absent")
	}
	// done: codeowners, protection, pr_template, review_bot (fresh) = 4. applicable: those four
	// plus agent_guidelines (ci_workflows dismissed, dependabot not applicable) = 5. unknown: linter.
	want := entity.ReadinessSummary{Done: 4, Applicable: 5, Unknown: 1, Status: entity.ReadinessCheckDone}
	if got[10] != want {
		t.Fatalf("summary = %+v, want %+v", got[10], want)
	}
	for name, n := range map[string]int{"listItems": h.store.count("listItems"), "listDismissals": h.store.count("listDismissals"), "listChecks": h.store.count("listChecks"), "reviews": h.reviews.calls} {
		if n != 1 {
			t.Fatalf("%s should be queried once, got %d", name, n)
		}
	}
	if !h.reviews.since[0].Equal(t0.Add(-30 * 24 * 60 * 60 * 1e9)) {
		t.Fatalf("reviews are read over 30 days: %v", h.reviews.since)
	}
}

func TestReadinessSummaries_ReviewBotGoesBackToUnknownWithoutReviews(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	seedChecked(h, 10)
	h.store.seedItems(10, entity.ReadinessItem{Key: entity.ReadinessReviewBot, State: entity.ReadinessDone})

	got, err := h.uc.ReadinessSummaries(context.Background(), []uint64{10})
	if err != nil {
		t.Fatal(err)
	}
	// Only review_bot is stored; with no reviews it is unknown, so nothing is done.
	if got[10].Done != 0 || got[10].Unknown != 1 {
		t.Fatalf("a stale review_bot must not count: %+v", got[10])
	}
}

func TestReadinessSummaries_CarriesTheFailureCode(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckFailed, ErrorCode: "github_unavailable"})

	got, err := h.uc.ReadinessSummaries(context.Background(), []uint64{10})
	if err != nil {
		t.Fatal(err)
	}
	if got[10].Status != entity.ReadinessCheckFailed || got[10].ErrorCode != "github_unavailable" {
		t.Fatalf("unexpected summary: %+v", got[10])
	}
}

func TestReadinessSummaries_StopsOnACanceledContext(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.uc.ReadinessSummaries(ctx, []uint64{10}); err == nil {
		t.Fatal("expected the cancellation")
	}
}

// The queue keeps a failed check's error_code when the check is queued again; only a failed check
// may show it, or the ring of a repository being re-checked would still claim the old failure.
func TestReadinessSummaries_ShowsTheErrorCodeOnlyForAFailedCheck(t *testing.T) {
	t.Parallel()
	h := newHarness(repoWeb, repoAPI)
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 10, Status: entity.ReadinessCheckPending, ErrorCode: "rate_limited"})
	h.store.seedCheck(entity.ReadinessCheck{RepositoryID: 11, Status: entity.ReadinessCheckFailed, ErrorCode: "forbidden"})

	got, err := h.uc.ReadinessSummaries(context.Background(), []uint64{10, 11})
	if err != nil {
		t.Fatalf("ReadinessSummaries() error: %v", err)
	}
	if got[10].ErrorCode != "" {
		t.Fatalf("a re-queued check shows no old error, got %q", got[10].ErrorCode)
	}
	if got[11].ErrorCode != "forbidden" {
		t.Fatalf("a failed check shows its error, got %q", got[11].ErrorCode)
	}
}
