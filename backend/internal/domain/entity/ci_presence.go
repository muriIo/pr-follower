package entity

// CIPresence is what PR Follower has learned about whether a repository runs CI on its PRs. GitHub
// cannot tell it: until the first check of a new commit reports (a Jenkins job still waiting for a
// queue, say), a PR in a repository with CI looks exactly like one in a repository without. The
// repository's own history can: it is the memory that keeps such a PR from being approved or merged
// before its CI even started.
type CIPresence string

const (
	CIPresenceUnknown CIPresence = ""        // nothing learned yet
	CIPresencePresent CIPresence = "present" // a PR of the repository reported a check
	CIPresenceAbsent  CIPresence = "absent"  // a PR of the repository was merged without any check
)

// LearnCIPresence is what a PR's CI teaches about its repository, and whether it teaches anything.
// Any check reported means the repository has CI. A PR merged without a single check means it has
// none. An open PR with no check teaches nothing: its CI may simply not have started yet.
func LearnCIPresence(ci CIStatus, merged bool) (CIPresence, bool) {
	switch ci {
	case CIStatusPending, CIStatusSuccess, CIStatusFailure:
		return CIPresencePresent, true
	case CIStatusNone:
		if merged {
			return CIPresenceAbsent, true
		}
	}
	return CIPresenceUnknown, false
}

// AwaitsCI reports whether a PR of the repository whose head commit has the given CI must wait for
// that CI to start: the repository is known to have CI, and none of its checks has reported yet.
func (r Repository) AwaitsCI(ci CIStatus) bool {
	return r.CIPresence == CIPresencePresent && ci == CIStatusNone
}
