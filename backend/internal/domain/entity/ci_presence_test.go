package entity_test

import (
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// A repository's CI memory learns from what its PRs show: any check reported on a PR's head means
// the repository has CI; a PR merged without a single check means it has none. A PR that is merely
// open without checks teaches nothing: its CI may not have started yet, which is what the memory is for.
func TestLearnCIPresence(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		ci     entity.CIStatus
		merged bool
		want   entity.CIPresence
		learns bool
	}{
		"a check running":                {entity.CIStatusPending, false, entity.CIPresencePresent, true},
		"checks passed":                  {entity.CIStatusSuccess, false, entity.CIPresencePresent, true},
		"a check failed":                 {entity.CIStatusFailure, false, entity.CIPresencePresent, true},
		"merged after its checks":        {entity.CIStatusSuccess, true, entity.CIPresencePresent, true},
		"open with no check yet":         {entity.CIStatusNone, false, entity.CIPresenceUnknown, false},
		"merged without a single check":  {entity.CIStatusNone, true, entity.CIPresenceAbsent, true},
		"a CI status nobody knows about": {entity.CIStatus(""), false, entity.CIPresenceUnknown, false},
	} {
		got, learns := entity.LearnCIPresence(tc.ci, tc.merged)
		if got != tc.want || learns != tc.learns {
			t.Errorf("%s: LearnCIPresence(%q, %v) = (%q, %v), want (%q, %v)", name, tc.ci, tc.merged, got, learns, tc.want, tc.learns)
		}
	}
}

// Only a repository known to have CI makes a PR with no check yet wait: an unknown repository or
// one without CI never holds anyone back, and a PR whose checks reported is judged by them instead.
func TestRepository_AwaitsCI(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		presence entity.CIPresence
		ci       entity.CIStatus
		want     bool
	}{
		"has CI, nothing reported yet":   {entity.CIPresencePresent, entity.CIStatusNone, true},
		"has CI, checks running":         {entity.CIPresencePresent, entity.CIStatusPending, false},
		"has CI, checks passed":          {entity.CIPresencePresent, entity.CIStatusSuccess, false},
		"no CI, nothing reported":        {entity.CIPresenceAbsent, entity.CIStatusNone, false},
		"not learned, nothing reported":  {entity.CIPresenceUnknown, entity.CIStatusNone, false},
		"has CI, unknown status ignored": {entity.CIPresencePresent, entity.CIStatus(""), false},
	} {
		repo := entity.Repository{CIPresence: tc.presence}
		if got := repo.AwaitsCI(tc.ci); got != tc.want {
			t.Errorf("%s: AwaitsCI = %v, want %v", name, got, tc.want)
		}
	}
}
