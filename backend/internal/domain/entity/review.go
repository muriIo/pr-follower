package entity

import (
	"strings"
	"time"
)

// ReviewState is what a reviewer decided in one review.
type ReviewState string

const (
	ReviewApproved         ReviewState = "APPROVED"
	ReviewChangesRequested ReviewState = "CHANGES_REQUESTED"
	ReviewCommented        ReviewState = "COMMENTED"
	ReviewDismissed        ReviewState = "DISMISSED"
	// ReviewUnknown is a draft (PENDING) or unrecognised review: nobody's decision yet.
	ReviewUnknown ReviewState = ""
)

// ReviewStateFromGitHub reads GitHub's state, spelled lowercase in webhooks and uppercase in REST.
func ReviewStateFromGitHub(s string) ReviewState {
	switch ReviewState(strings.ToUpper(s)) {
	case ReviewApproved:
		return ReviewApproved
	case ReviewChangesRequested:
		return ReviewChangesRequested
	case ReviewCommented:
		return ReviewCommented
	case ReviewDismissed:
		return ReviewDismissed
	default:
		return ReviewUnknown
	}
}

// PullRequestReview is one review GitHub recorded on a PR, kept by GitHub's review id.
type PullRequestReview struct {
	GitHubReviewID int64
	PullRequestID  uint64
	ReviewerLogin  string
	// ReviewerType is GitHub's account type for the reviewer ("Bot", "User", ...); "" when not known yet.
	ReviewerType string
	State        ReviewState
	// CommitSHA is the commit the reviewer looked at; an approval only covers that commit.
	CommitSHA   string
	SubmittedAt time.Time
}

// IsBot reports whether a bot wrote the review: GitHub's account type when known, otherwise the
// "[bot]" suffix GitHub gives every app account's login.
func (r PullRequestReview) IsBot() bool {
	if r.ReviewerType == "" {
		return strings.HasSuffix(r.ReviewerLogin, "[bot]")
	}
	return r.ReviewerType == "Bot"
}

// Supersedes reports whether r may replace the stored version of the same review: a dismissal is
// final, so a late or redelivered "submitted" never revives a dismissed review (ADR-0011).
func (r PullRequestReview) Supersedes(prev PullRequestReview) bool {
	return prev.State != ReviewDismissed || r.State == ReviewDismissed
}

// ReviewDecision is where one reviewer stands on a PR: the latest decision they recorded.
type ReviewDecision struct {
	Reviewer    string      `json:"reviewer"`
	State       ReviewState `json:"state"`
	CommitSHA   string      `json:"commit_sha"`
	SubmittedAt time.Time   `json:"submitted_at"`
	// Current is false when the PR has new commits since: the reviewer looked at older code.
	Current bool `json:"current"`
}
