package briefmodel_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
)

func TestDetail_HidesTheKeyAndStaysShort(t *testing.T) {
	t.Parallel()
	if got := briefmodel.Detail("key sk-secret refused", "sk-secret"); got != "key [key] refused" {
		t.Errorf("got %q", got)
	}
	if got := briefmodel.Detail("no key set", ""); got != "no key set" {
		t.Errorf("an empty key changes nothing, got %q", got)
	}
	got := briefmodel.Detail(strings.Repeat("é", 2000), "k")
	if len(got) > 400 || !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Errorf("a long message is cut on a letter: %d bytes, valid %v", len(got), utf8.ValidString(got))
	}
}
