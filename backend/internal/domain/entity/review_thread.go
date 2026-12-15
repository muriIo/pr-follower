package entity

// ReviewThread is one review thread on a PR as GitHub reports it: its first comment (who
// started it and what they wrote) and where the conversation stands.
type ReviewThread struct {
	AuthorLogin string
	// AuthorType is GitHub's GraphQL type of the first comment's author: "Bot", "User", ...
	AuthorType      string
	AuthorAvatarURL string
	Body            string
	URL             string
	Path            string
	// Line is the line the thread is on; 0 when GitHub no longer maps it (an outdated thread).
	Line       int
	Resolved   bool
	ResolvedBy string
	// Outdated is true when the code the thread was about has changed since.
	Outdated bool
	// CommentCount counts every comment in the thread, the first one included.
	CommentCount int
}

// IsBot reports whether a GitHub App account (a review bot, a code scanner) started the thread.
func (t ReviewThread) IsBot() bool { return t.AuthorType == "Bot" }

// ReviewThreadList is the threads read from a PR and how many it has in all; Total is larger
// than len(Threads) when GitHub's page did not hold them all.
type ReviewThreadList struct {
	Threads []ReviewThread
	Total   int
}

// FindingSeverity is how serious a bot says a finding is, on a scale shared across bots.
type FindingSeverity string

const (
	FindingSeverityHigh   FindingSeverity = "high"
	FindingSeverityMedium FindingSeverity = "medium"
	FindingSeverityLow    FindingSeverity = "low"
	// FindingSeverityNone is a finding whose bot marks no severity: never guessed.
	FindingSeverityNone FindingSeverity = ""
)

// BotFinding is a review bot's thread condensed for the reviewer.
type BotFinding struct {
	Bot          string          `json:"bot"`
	BotAvatarURL string          `json:"bot_avatar_url"`
	Severity     FindingSeverity `json:"severity"`
	// Summary is the finding's first sentence as plain text, capped for one line.
	Summary string `json:"summary"`
	// Text is the whole finding as plain text, without the bot's markup and tooling blocks.
	Text       string `json:"text"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	Owned      bool   `json:"owned"`
	Resolved   bool   `json:"resolved"`
	ResolvedBy string `json:"resolved_by"`
	Outdated   bool   `json:"outdated"`
	Replies    int    `json:"replies"`
	URL        string `json:"url"`
}
