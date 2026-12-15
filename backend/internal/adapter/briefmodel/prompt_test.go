package briefmodel_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// The token counts are what Ollama 0.24 reported on 2026-12-15 with a window of 16,384.
func TestCheckPromptRead(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		bytes  int
		tokens int64
		cut    bool
	}{
		{"a whole brief prompt", 17580, 4983, false},
		{"whole, near the window", 29579, 15267, false},
		{"just over the window", 33779, 16384, true},
		{"far over the window", 166000, 16384, true},
		{"a window that is not a multiple of 4096", 166000, 10000, true},
		{"the server does not say", 166000, 0, false},
		{"a tiny prompt", 40, 11, false},
	}
	for _, c := range cases {
		err := briefmodel.CheckPromptRead(entity.BriefPrompt{System: "sys", User: strings.Repeat("x", c.bytes-3)}, c.tokens)
		if errors.Is(err, entity.ErrBriefPromptCut) != c.cut || (err != nil) != c.cut {
			t.Errorf("%s: err = %v, want cut = %v", c.name, err, c.cut)
		}
	}
}
