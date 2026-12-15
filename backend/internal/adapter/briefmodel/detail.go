package briefmodel

import (
	"strings"
	"unicode/utf8"
)

// maxDetail caps a provider's message in bytes: one explanation, not a page.
const maxDetail = 300

// Detail is a provider's own error message made safe to log and show: without the key, which some
// servers repeat, and short.
func Detail(msg, key string) string {
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[key]")
	}
	if len(msg) <= maxDetail {
		return msg
	}
	cut := maxDetail
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}
