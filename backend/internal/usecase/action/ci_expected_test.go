package action_test

import (
	"errors"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/action"
)

// A repository known to run CI whose PR has no check yet (Jenkins has not queued it, say) is not a
// PR without CI: approving or merging it waits, on the server too, until a check reports.
func TestCIExpected_BlocksApprovingAndMergingUntilACheckReports(t *testing.T) {
	t.Parallel()
	f := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
	f.repos.ciPresence = entity.CIPresencePresent

	if err := f.uc.ApprovePR(ctx, 1, 1, ""); !errors.Is(err, entity.ErrChecksExpected) {
		t.Fatalf("approve: expected ErrChecksExpected, got %v", err)
	}
	if err := f.uc.MergePR(ctx, 1, 1, ""); !errors.Is(err, entity.ErrChecksExpected) {
		t.Fatalf("merge: expected ErrChecksExpected, got %v", err)
	}
	if len(f.gh.approved) != 0 || len(f.gh.merged) != 0 || len(f.pub.events) != 0 || len(f.reviews.saved) != 0 {
		t.Fatalf("nothing may be written, stored or announced: approved=%v merged=%v", f.gh.approved, f.gh.merged)
	}

	// The CI reports: the PR is judged by its checks again.
	f.gh.runs = map[string][]entity.CheckRun{headOf11: {passed("build")}}
	if err := f.uc.ApprovePR(ctx, 1, 1, ""); err != nil {
		t.Fatalf("approve after the CI reported: %v", err)
	}
	if err := f.uc.MergePR(ctx, 1, 1, ""); err != nil {
		t.Fatalf("merge after the CI reported: %v", err)
	}
}

// When the CI is down the user can choose to act without waiting for it.
func TestCIExpected_TheUserCanActWithoutWaiting(t *testing.T) {
	t.Parallel()
	f := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
	f.repos.ciPresence = entity.CIPresencePresent

	if err := f.uc.ApprovePR(ctx, 1, 1, "", action.WithoutWaitingForCI()); err != nil {
		t.Fatalf("approve without waiting: %v", err)
	}
	if err := f.uc.MergePR(ctx, 1, 1, "", action.WithoutWaitingForCI()); err != nil {
		t.Fatalf("merge without waiting: %v", err)
	}
	if len(f.gh.approved) != 1 || len(f.gh.merged) != 1 {
		t.Fatalf("approved=%v merged=%v", f.gh.approved, f.gh.merged)
	}
}

// Not waiting for CI to start is not ignoring a CI that is running: those checks still block.
func TestCIExpected_ActingWithoutWaitingNeverSkipsRunningChecks(t *testing.T) {
	t.Parallel()
	f := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
	f.repos.ciPresence = entity.CIPresencePresent
	f.gh.runs = map[string][]entity.CheckRun{headOf11: {running("test")}}

	if err := f.uc.ApprovePR(ctx, 1, 1, "", action.WithoutWaitingForCI()); !errors.Is(err, entity.ErrChecksRunning) {
		t.Fatalf("approve: expected ErrChecksRunning, got %v", err)
	}
	if err := f.uc.MergePR(ctx, 1, 1, "", action.WithoutWaitingForCI()); !errors.Is(err, entity.ErrChecksRunning) {
		t.Fatalf("merge: expected ErrChecksRunning, got %v", err)
	}
}

func TestCIExpected_ARepositoryWithoutOrNotYetKnownCIWaitsForNothing(t *testing.T) {
	t.Parallel()
	for _, presence := range []entity.CIPresence{entity.CIPresenceAbsent, entity.CIPresenceUnknown} {
		f := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
		f.repos.ciPresence = presence
		if err := f.uc.ApprovePR(ctx, 1, 1, ""); err != nil {
			t.Fatalf("%q: approve: %v", presence, err)
		}
		if err := f.uc.MergePR(ctx, 1, 1, ""); err != nil {
			t.Fatalf("%q: merge: %v", presence, err)
		}
	}
}

// Only a write waits: an approval GitHub already has, and a PR GitHub already merged, converge.
func TestCIExpected_DoesNotStandInTheWayOfWhatNeedsNoWrite(t *testing.T) {
	t.Parallel()
	approved := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
	approved.repos.ciPresence = entity.CIPresencePresent
	approved.gh.reviews[11] = []entity.PullRequestReview{{GitHubReviewID: 7, ReviewerLogin: "octocat", State: entity.ReviewApproved, CommitSHA: headOf11}}
	if err := approved.uc.ApprovePR(ctx, 1, 1, ""); err != nil {
		t.Fatalf("an existing approval converges: %v", err)
	}

	merged := newFixture(fakeTokens{}, openPR(1, 11, "alice"))
	merged.repos.ciPresence = entity.CIPresencePresent
	merged.gh.live[11].Open, merged.gh.live[11].Merged = false, true
	if err := merged.uc.MergePR(ctx, 1, 1, ""); err != nil {
		t.Fatalf("a merged PR converges: %v", err)
	}
}

// The batch only takes PRs with green CI, so it never needs to skip the wait.
func TestBatchApproveAndMerge_StopsAtAPRWhoseCIIsExpected(t *testing.T) {
	t.Parallel()
	f := newFixture(fakeTokens{}, openPR(2, 12, "dependabot[bot]"))
	f.repos.ciPresence = entity.CIPresencePresent

	done, err := f.uc.BatchApproveAndMerge(ctx, 1, []uint64{2}, "squash")
	if !errors.Is(err, entity.ErrChecksExpected) || len(done) != 0 {
		t.Fatalf("expected ErrChecksExpected and nothing done, got %v, %v", done, err)
	}
}
