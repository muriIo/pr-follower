package service_test

import (
	"slices"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/service"
)

func TestAuthorTurnReasons(t *testing.T) {
	t.Parallel()
	mine := func(mutate ...func(*entity.PullRequest)) entity.PullRequest {
		pr := entity.PullRequest{State: entity.PRStateOpen, AuthorLogin: "Me", HeadSHA: "head",
			CIStatus: entity.CIStatusSuccess, MergeableState: entity.MergeableStateBlocked}
		for _, m := range mutate {
			m(&pr)
		}
		return pr
	}
	approvedHead := review(1, "bia", entity.ReviewApproved, "head", 1)

	cases := []struct {
		name    string
		pr      entity.PullRequest
		reviews []entity.PullRequestReview
		reader  string
		want    []entity.AuthorTurnReason
	}{
		{"nothing to do while reviewers have it", mine(), nil, "me", nil},
		{"someone else's PR is never my author turn",
			mine(func(p *entity.PullRequest) { p.AuthorLogin = "bia"; p.CIStatus = entity.CIStatusFailure }), nil, "me", nil},
		{"no reader login, no turn", mine(func(p *entity.PullRequest) { p.CIStatus = entity.CIStatusFailure }), nil, "", nil},
		{"a draft is still being written: never a turn",
			mine(func(p *entity.PullRequest) { p.IsDraft = true; p.CIStatus = entity.CIStatusFailure }), nil, "me", nil},
		{"a closed PR is never a turn",
			mine(func(p *entity.PullRequest) { p.State = entity.PRStateClosed; p.CIStatus = entity.CIStatusFailure }), nil, "me", nil},
		{"failing CI", mine(func(p *entity.PullRequest) { p.CIStatus = entity.CIStatusFailure }), nil, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnCIFailed}},
		{"conflicts", mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateConflicting }), nil, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnConflicts}},
		{"changes requested on the head", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewChangesRequested, "head", 1)}, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnChangesRequested}},
		{"changes requested on an older commit: I pushed since, the reviewer has it", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewChangesRequested, "old", 1)}, "me", nil},
		{"a change request later approved no longer stands", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewChangesRequested, "head", 1), review(2, "bia", entity.ReviewApproved, "head", 2)}, "me", nil},
		{"a comment never undoes a change request", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewChangesRequested, "head", 1), review(2, "bia", entity.ReviewCommented, "head", 2)}, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnChangesRequested, entity.AuthorTurnReviewerCommented}},
		{"a review bot's comment on the head is not my turn", mine(),
			[]entity.PullRequestReview{review(1, "coderabbitai[bot]", entity.ReviewCommented, "head", 1)}, "me", nil},
		{"a review bot's change request is not my turn", mine(),
			[]entity.PullRequestReview{botReview(review(1, "copilot-pull-request-reviewer", entity.ReviewChangesRequested, "head", 1))}, "me", nil},
		{"a review bot's approval does not make it ready to merge",
			mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateClean }),
			[]entity.PullRequestReview{review(1, "renovate[bot]", entity.ReviewApproved, "head", 1)}, "me", nil},
		{"a bot comment after my reply does not undo it", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewCommented, "head", 1), review(2, "me", entity.ReviewCommented, "head", 2),
				review(3, "coderabbitai[bot]", entity.ReviewCommented, "head", 3)}, "me", nil},
		{"a reviewer commented on the head", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewCommented, "head", 1)}, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnReviewerCommented}},
		{"I replied after the comment: back with the reviewer", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewCommented, "head", 1), review(2, "ME", entity.ReviewCommented, "head", 2)}, "me", nil},
		{"a comment after my reply is new", mine(),
			[]entity.PullRequestReview{review(1, "me", entity.ReviewCommented, "head", 1), review(2, "bia", entity.ReviewCommented, "head", 2)}, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnReviewerCommented}},
		{"a comment on an older commit is answered by the push", mine(),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewCommented, "old", 1)}, "me", nil},
		{"approved, green and mergeable: mine to merge", mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateClean }),
			[]entity.PullRequestReview{approvedHead}, "me", []entity.AuthorTurnReason{entity.AuthorTurnReadyToMerge}},
		{"a repository without CI can be ready to merge", mine(func(p *entity.PullRequest) {
			p.MergeableState = entity.MergeableStateClean
			p.CIStatus = entity.CIStatusNone
		}), []entity.PullRequestReview{approvedHead}, "me", []entity.AuthorTurnReason{entity.AuthorTurnReadyToMerge}},
		{"mergeable without any approval is not ready: GitHub may not require one, the team does",
			mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateClean }), nil, "me", nil},
		{"an approval of an older commit does not make it ready", mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateClean }),
			[]entity.PullRequestReview{review(1, "bia", entity.ReviewApproved, "old", 1)}, "me", nil},
		{"my own approval counts for nobody", mine(func(p *entity.PullRequest) { p.MergeableState = entity.MergeableStateClean }),
			[]entity.PullRequestReview{review(1, "me", entity.ReviewApproved, "head", 1)}, "me", nil},
		{"blocked by branch protection is not ready", mine(), []entity.PullRequestReview{approvedHead}, "me", nil},
		{"CI still running is not ready", mine(func(p *entity.PullRequest) {
			p.MergeableState = entity.MergeableStateClean
			p.CIStatus = entity.CIStatusPending
		}), []entity.PullRequestReview{approvedHead}, "me", nil},
		{"every reason at once, most pressing first", mine(func(p *entity.PullRequest) {
			p.CIStatus = entity.CIStatusFailure
			p.MergeableState = entity.MergeableStateConflicting
		}), []entity.PullRequestReview{review(1, "bia", entity.ReviewChangesRequested, "head", 1), review(2, "caio", entity.ReviewCommented, "head", 2)}, "me",
			[]entity.AuthorTurnReason{entity.AuthorTurnChangesRequested, entity.AuthorTurnReviewerCommented, entity.AuthorTurnCIFailed, entity.AuthorTurnConflicts}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := service.AuthorTurnReasons(tc.reviews, tc.pr, tc.reader)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("AuthorTurnReasons() = %v, want %v", got, tc.want)
			}
		})
	}
}
