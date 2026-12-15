package service

import (
	"strings"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

type TurnStateInput struct {
	PR                        entity.PullRequest
	OwnedFiles                []entity.ChangedFile
	ExistingState             entity.UserPRState
	ApprovedByMeSHA           string
	TeammateApprovedAtSHA     string
	UserActedAtSHA            string
	AuthorRepliedAfterUserAct bool
	// ReaderLogin is who the turn is computed for: a PR they wrote is never theirs to review.
	ReaderLogin string
}

func ComputeTurnState(in TurnStateInput) entity.TurnState {
	if in.PR.State == entity.PRStateMerged || in.PR.State == entity.PRStateClosed {
		return entity.TurnStateMergedOrClosed
	}

	if in.ExistingState.IsSnoozedFor(in.PR.HeadSHA, in.PR.CIStatus) {
		return entity.TurnStateSnoozed
	}

	if len(in.OwnedFiles) == 0 {
		return entity.TurnStateHiddenGate
	}

	if in.ReaderLogin != "" && strings.EqualFold(in.ReaderLogin, in.PR.AuthorLogin) {
		return entity.TurnStateAuthoredByMe
	}

	if !in.PR.IsReadyForReviewGate() {
		return entity.TurnStateHiddenGate
	}

	if in.ApprovedByMeSHA != "" && in.ApprovedByMeSHA == in.PR.HeadSHA {
		return entity.TurnStateApprovedByMe
	}

	if in.TeammateApprovedAtSHA != "" && in.TeammateApprovedAtSHA == in.PR.HeadSHA {
		return entity.TurnStateTeammateApproved
	}

	if in.UserActedAtSHA != "" && in.UserActedAtSHA == in.PR.HeadSHA && !in.AuthorRepliedAfterUserAct {
		return entity.TurnStateWaitingOnAuthor
	}

	return entity.TurnStateWaitingOnMe
}
