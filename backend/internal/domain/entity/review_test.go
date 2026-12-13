package entity_test

import (
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func TestReviewStateFromGitHub_NormalisesBothSpellings(t *testing.T) {
	t.Parallel()
	cases := map[string]entity.ReviewState{
		"approved":          entity.ReviewApproved, // webhook payloads
		"APPROVED":          entity.ReviewApproved, // REST list
		"changes_requested": entity.ReviewChangesRequested,
		"CHANGES_REQUESTED": entity.ReviewChangesRequested,
		"commented":         entity.ReviewCommented,
		"DISMISSED":         entity.ReviewDismissed,
		"PENDING":           entity.ReviewUnknown, // a draft review is nobody's decision
		"":                  entity.ReviewUnknown,
	}
	for in, want := range cases {
		if got := entity.ReviewStateFromGitHub(in); got != want {
			t.Errorf("ReviewStateFromGitHub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPullRequestReview_SupersedesNeverRevivesADismissedReview(t *testing.T) {
	t.Parallel()
	approved := entity.PullRequestReview{GitHubReviewID: 1, State: entity.ReviewApproved}
	dismissed := entity.PullRequestReview{GitHubReviewID: 1, State: entity.ReviewDismissed}

	if !dismissed.Supersedes(approved) {
		t.Error("a dismissal must replace the approval it dismisses")
	}
	if approved.Supersedes(dismissed) {
		t.Error("a late or redelivered 'submitted' must not revive a dismissed review")
	}
	if !approved.Supersedes(approved) {
		t.Error("the same state converges")
	}
}

func TestPullRequestReview_IsBot(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		review entity.PullRequestReview
		want   bool
	}{
		{"type Bot", entity.PullRequestReview{ReviewerLogin: "copilot", ReviewerType: "Bot"}, true},
		{"type User wins over a bot-looking login", entity.PullRequestReview{ReviewerLogin: "x[bot]", ReviewerType: "User"}, false},
		{"type unknown, login suffix", entity.PullRequestReview{ReviewerLogin: "copilot-pull-request-reviewer[bot]"}, true},
		{"type unknown, plain login", entity.PullRequestReview{ReviewerLogin: "bob"}, false},
		{"type User", entity.PullRequestReview{ReviewerLogin: "bob", ReviewerType: "User"}, false},
	}
	for _, c := range cases {
		if got := c.review.IsBot(); got != c.want {
			t.Errorf("%s: IsBot() = %v, want %v", c.name, got, c.want)
		}
	}
}
