package entity_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func TestBriefStateOf_NamesWhatAnErrorProvesAboutTheProvider(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err   error
		state entity.BriefState
		ok    bool
	}{
		{nil, entity.BriefStateReady, true},
		{fmt.Errorf("probe: %w", entity.ErrBriefKeyRefused), entity.BriefStateKeyRefused, true},
		{entity.ErrBriefModelNotFound, entity.BriefStateModelNotFound, true},
		{entity.ErrBriefMisconfigured, entity.BriefStateMisconfigured, true},
		{&entity.BriefRetryError{RetryAt: time.Now(), Detail: "rate limited"}, entity.BriefStateUnreachable, true},
		// The key and the model are right; only a generation finds out there is nothing to pay it with.
		{entity.ErrBriefNoCredits, entity.BriefStateReady, true},
		{context.Canceled, "", false},
		{entity.ErrBriefDailyLimit, "", false},
	}
	for _, c := range cases {
		state, ok := entity.BriefStateOf(c.err)
		if state != c.state || ok != c.ok {
			t.Errorf("BriefStateOf(%v) = %q, %v; want %q, %v", c.err, state, ok, c.state, c.ok)
		}
	}
}

func TestBriefRetryError_IsProviderUnavailableAndKeepsItsTime(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	err := fmt.Errorf("generate: %w", &entity.BriefRetryError{RetryAt: at, Detail: "overloaded"})
	if !errors.Is(err, entity.ErrBriefProviderUnavailable) {
		t.Fatal("a retry error is a provider unavailable error")
	}
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || !retry.RetryAt.Equal(at) {
		t.Fatalf("the retry time is kept, got %v", retry)
	}
}

func TestBriefRetryError_SaysATimeOnlyWhenTheProviderGaveOne(t *testing.T) {
	t.Parallel()
	if got := (&entity.BriefRetryError{Detail: "overloaded"}).Error(); got != "the ai provider is unavailable: overloaded" {
		t.Errorf("got %q", got)
	}
}

func TestBriefErrorCode_NamesEveryBriefFailure(t *testing.T) {
	t.Parallel()
	for err, code := range map[error]string{
		entity.ErrBriefOff: "brief_off", entity.ErrBriefMisconfigured: "brief_misconfigured",
		entity.ErrBriefKeyRefused: "brief_key_refused", entity.ErrBriefModelNotFound: "brief_model_not_found",
		entity.ErrBriefPromptCut:  "brief_prompt_cut",
		entity.ErrBriefNoCredits:  "brief_no_credits",
		&entity.BriefRetryError{}: "brief_provider_busy", entity.ErrBriefProviderUnavailable: "brief_provider_unavailable", entity.ErrBriefDailyLimit: "brief_daily_limit",
		entity.ErrBriefRepositoryDisabled: "brief_repository_disabled", entity.ErrNotFound: "",
	} {
		if got := entity.BriefErrorCode(fmt.Errorf("x: %w", err)); got != code {
			t.Errorf("BriefErrorCode(%v) = %q, want %q", err, got, code)
		}
	}
}
