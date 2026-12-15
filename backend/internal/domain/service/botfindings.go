package service

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

const (
	// findingSummaryMax caps a finding's one-line summary, in characters.
	findingSummaryMax = 140
	// findingTextMax bounds a finding's full text, in characters.
	findingTextMax = 4000
)

var (
	findingHTMLComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	findingSummaryTag  = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	findingDetailsTag  = regexp.MustCompile(`</?details[^>]*>`)
	findingFooter      = regexp.MustCompile(`(?m)^---\s*$`)
	findingImage       = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	findingLink        = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	findingTag         = regexp.MustCompile(`<[^>]+>`)
	findingHeading     = regexp.MustCompile(`^(?:#{1,6}\s+|>\s?)`)
	findingBlankLines  = regexp.MustCompile(`\n\s*\n`)

	// CodeRabbit: "**<picture>…</picture> Major** · **Category** · **Effort**" on a line of its own.
	codeRabbitMarkerLine = regexp.MustCompile(`(?m)^\*\*<picture>.*$`)
	codeRabbitSeverity   = regexp.MustCompile(`</picture>\s*(Critical|Major|Minor|Trivial|Nitpick|Info)\*\*`)
	// CodeRabbit's older format: "_⚠️ Potential issue_" on a line of its own.
	codeRabbitLegacyLine = regexp.MustCompile(`(?m)^_(⚠️ Potential issue|🛠️ Refactor suggestion|🧹 Nitpick[^_]*|💡 Verification agent[^_]*)_\s*$`)
	// Codex: a "![P1 Badge](…)" image before the title.
	priorityBadge = regexp.MustCompile(`!\[P([0-3]) Badge\]`)
	// A leading "[P2]" tag (Claude and others).
	priorityTag = regexp.MustCompile(`^\[P([0-3])\]\s*`)
	// A coloured word before the title: "🟡 Medium · Title" (Sourcery), "🟡 Medium (Reliability): Title"
	// (heydeer). Without the coloured dot only "Medium · Title" counts: "Low memory: ..." is a sentence.
	severityWord = regexp.MustCompile(`^(?:(?:🔴|🟠|🟡|🟢|🔵)\s*(Critical|High|Medium|Low)(?:\s*\([^)]*\))?\s*[·:]|(Critical|High|Medium|Low)\s*·)\s*`)
)

// CondenseFinding reads a review bot's comment: the severity the bot marked (none when it marks
// none, never guessed), its first sentence for a one-line summary, and its whole text. Both are
// plain text: HTML, markdown marks, suggestion blocks, the bot's tooling blocks and footers go.
func CondenseFinding(body string) (severity entity.FindingSeverity, summary, text string) {
	severity = markedSeverity(body)
	paragraphs := findingParagraphs(body)
	if len(paragraphs) == 0 {
		return severity, "", ""
	}
	if m := priorityTag.FindStringSubmatch(paragraphs[0]); m != nil {
		if severity == entity.FindingSeverityNone {
			severity = prioritySeverity(m[1])
		}
		paragraphs[0] = paragraphs[0][len(m[0]):]
	}
	if m := severityWord.FindStringSubmatch(paragraphs[0]); m != nil {
		if severity == entity.FindingSeverityNone {
			severity = wordSeverity(m[1] + m[2])
		}
		paragraphs[0] = paragraphs[0][len(m[0]):]
	}
	paragraphs[0] = strings.TrimLeftFunc(paragraphs[0], func(r rune) bool {
		return unicode.Is(unicode.So, r) || unicode.IsSpace(r) || r == '\uFE0F'
	})
	text = capRunes(strings.Join(paragraphs, "\n\n"), findingTextMax)
	return severity, capAtWord(firstSentence(paragraphs[0]), findingSummaryMax), text
}

// BotFindings condenses the review bots' threads for a reader (people's threads are not
// findings): open ones on files the reader owns first, then open ones elsewhere, then resolved
// or outdated ones; by path and line within each group.
func BotFindings(threads []entity.ReviewThread, owned func(path string) bool) []entity.BotFinding {
	out := []entity.BotFinding{}
	for _, th := range threads {
		if !th.IsBot() {
			continue
		}
		severity, summary, text := CondenseFinding(th.Body)
		replies := th.CommentCount - 1
		if replies < 0 {
			replies = 0
		}
		out = append(out, entity.BotFinding{
			Bot: th.AuthorLogin, BotAvatarURL: th.AuthorAvatarURL, Severity: severity, Summary: summary, Text: text,
			Path: th.Path, Line: th.Line, Owned: owned(th.Path), Resolved: th.Resolved, ResolvedBy: th.ResolvedBy,
			Outdated: th.Outdated, Replies: replies, URL: th.URL,
		})
	}
	group := func(f entity.BotFinding) int {
		switch {
		case f.Resolved || f.Outdated:
			return 2
		case f.Owned:
			return 0
		default:
			return 1
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ga, gb := group(a), group(b); ga != gb {
			return ga < gb
		}
		if a.Owned != b.Owned {
			return a.Owned
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Line < b.Line
	})
	return out
}

// markedSeverity reads the severity markers found in the raw body.
func markedSeverity(body string) entity.FindingSeverity {
	if m := codeRabbitSeverity.FindStringSubmatch(body); m != nil {
		switch m[1] {
		case "Critical", "Major":
			return entity.FindingSeverityHigh
		case "Minor":
			return entity.FindingSeverityMedium
		default:
			return entity.FindingSeverityLow
		}
	}
	if m := codeRabbitLegacyLine.FindStringSubmatch(body); m != nil {
		if strings.Contains(m[1], "Potential issue") {
			return entity.FindingSeverityMedium
		}
		return entity.FindingSeverityLow
	}
	if m := priorityBadge.FindStringSubmatch(body); m != nil {
		return prioritySeverity(m[1])
	}
	return entity.FindingSeverityNone
}

func prioritySeverity(level string) entity.FindingSeverity {
	switch level {
	case "0", "1":
		return entity.FindingSeverityHigh
	case "2":
		return entity.FindingSeverityMedium
	default:
		return entity.FindingSeverityLow
	}
}

func wordSeverity(word string) entity.FindingSeverity {
	switch word {
	case "Critical", "High":
		return entity.FindingSeverityHigh
	case "Medium":
		return entity.FindingSeverityMedium
	default:
		return entity.FindingSeverityLow
	}
}

// findingParagraphs turns a comment's markdown into plain-text paragraphs.
func findingParagraphs(body string) []string {
	s := strings.ReplaceAll(body, "\r\n", "\n")
	s = findingHTMLComment.ReplaceAllString(s, "")
	if inner := withoutDetails(s); strings.TrimSpace(withoutFences(inner)) != "" {
		s = inner
	} else {
		// The whole finding sits in <details> (gitar): unwrap it, its summary as the title.
		s = findingSummaryTag.ReplaceAllString(s, "$1\n\n")
		s = findingDetailsTag.ReplaceAllString(s, "")
	}
	s = withoutFences(s)
	if loc := findingFooter.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	s = codeRabbitMarkerLine.ReplaceAllString(s, "")
	s = codeRabbitLegacyLine.ReplaceAllString(s, "")
	s = findingImage.ReplaceAllString(s, "")
	s = findingLink.ReplaceAllString(s, "$1")
	s = findingTag.ReplaceAllString(s, "")
	s = strings.NewReplacer("**", "", "__", "", "`", "").Replace(s)

	var paragraphs []string
	for _, block := range findingBlankLines.Split(s, -1) {
		var lines []string
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(findingHeading.ReplaceAllString(strings.TrimSpace(line), ""))
			if line != "" {
				lines = append(lines, strings.Join(strings.Fields(line), " "))
			}
		}
		if len(lines) > 0 {
			paragraphs = append(paragraphs, strings.Join(lines, "\n"))
		}
	}
	return paragraphs
}

// withoutDetails drops <details> blocks (a bot's "prompt for AI agents", collapsed logs), the
// innermost first so nested ones go too.
func withoutDetails(s string) string {
	for {
		open := strings.LastIndex(s, "<details")
		if open < 0 {
			return s
		}
		end := strings.Index(s[open:], "</details>")
		if end < 0 {
			return s[:open]
		}
		s = s[:open] + s[open+end+len("</details>"):]
	}
}

// withoutFences drops fenced code blocks (suggestions, commands). A fence ends at a line opening
// with at least as many backticks as it began with, so a longer fence can hold a shorter one.
func withoutFences(s string) string {
	var out []string
	open := 0
	for _, line := range strings.Split(s, "\n") {
		trimmed := strings.TrimSpace(line)
		ticks := len(trimmed) - len(strings.TrimLeft(trimmed, "`"))
		switch {
		case open == 0 && ticks >= 3:
			open = ticks
		case open > 0 && ticks >= open:
			open = 0
		case open == 0:
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// firstSentence is the paragraph up to its first ".", "!" or "?" followed by a space; an
// ellipsis ("...") does not end it.
func firstSentence(p string) string {
	p = strings.ReplaceAll(p, "\n", " ")
	for i, r := range p {
		if r != '.' && r != '!' && r != '?' || r == '.' && i > 0 && p[i-1] == '.' {
			continue
		}
		next := i + utf8.RuneLen(r)
		if next < len(p) && p[next] == ' ' {
			return p[:next]
		}
	}
	return p
}

// capAtWord cuts s after the last whole word that fits in max characters, with an ellipsis.
func capAtWord(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	cut := string(runes[:max])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:") + "…"
}

func capRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
