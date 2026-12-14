package service

import (
	"strings"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// AuthorTurnReasons says why a PR the reader wrote is back in their hands, most pressing first;
// none while it is with its reviewers. Reviews count only on the head commit: a push answers
// everything said about older code. A draft is still being written, so it is never a turn.
// Review bots never move the turn: their findings are information for the reviewer.
func AuthorTurnReasons(reviews []entity.PullRequestReview, pr entity.PullRequest, readerLogin string) []entity.AuthorTurnReason {
	if readerLogin == "" || !strings.EqualFold(readerLogin, pr.AuthorLogin) || pr.State != entity.PRStateOpen || pr.IsDraft {
		return nil
	}
	author := strings.ToLower(pr.AuthorLogin)

	decision := map[string]entity.PullRequestReview{} // each reviewer's latest decision
	var latestReply, latestComment *entity.PullRequestReview
	for i := range reviews {
		r := &reviews[i]
		login := strings.ToLower(r.ReviewerLogin)
		if r.State == entity.ReviewUnknown || login == "" || r.IsBot() {
			continue
		}
		if login == author {
			if r.CommitSHA == pr.HeadSHA && r.State != entity.ReviewDismissed && (latestReply == nil || later(*r, *latestReply)) {
				latestReply = r
			}
			continue
		}
		if r.State == entity.ReviewCommented {
			if r.CommitSHA == pr.HeadSHA && (latestComment == nil || later(*r, *latestComment)) {
				latestComment = r
			}
			continue
		}
		if cur, ok := decision[login]; !ok || later(*r, cur) {
			decision[login] = *r
		}
	}

	changesRequested, approved := false, false
	for _, d := range decision {
		if d.CommitSHA != pr.HeadSHA {
			continue
		}
		changesRequested = changesRequested || d.State == entity.ReviewChangesRequested
		approved = approved || d.State == entity.ReviewApproved
	}

	var reasons []entity.AuthorTurnReason
	if changesRequested {
		reasons = append(reasons, entity.AuthorTurnChangesRequested)
	}
	if latestComment != nil && (latestReply == nil || later(*latestComment, *latestReply)) {
		reasons = append(reasons, entity.AuthorTurnReviewerCommented)
	}
	if pr.CIStatus == entity.CIStatusFailure {
		reasons = append(reasons, entity.AuthorTurnCIFailed)
	}
	if pr.MergeableState == entity.MergeableStateConflicting {
		reasons = append(reasons, entity.AuthorTurnConflicts)
	}
	ciDone := pr.CIStatus == entity.CIStatusSuccess || pr.CIStatus == entity.CIStatusNone
	if len(reasons) == 0 && approved && ciDone && pr.MergeableState == entity.MergeableStateClean {
		reasons = append(reasons, entity.AuthorTurnReadyToMerge)
	}
	return reasons
}
