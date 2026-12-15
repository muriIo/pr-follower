package entity

import (
	"errors"
	"fmt"
	"time"
)

// "Brief me" (docs/implementation-plan.md §8): an on-demand AI briefing of a PR for one reader, made
// by the one AI provider the operator configured (ADR-0018).

var (
	// ErrBriefOff means the operator configured no AI provider: briefs do not exist on this deployment.
	ErrBriefOff = errors.New("ai briefs are off on this deployment")
	// ErrBriefMisconfigured means a BRIEF_* setting is wrong; the problems say which.
	ErrBriefMisconfigured = errors.New("the ai brief settings are wrong")
	// ErrBriefKeyRefused means the provider refused the operator's key (BRIEF_API_KEY).
	ErrBriefKeyRefused = errors.New("the ai provider refused the key")
	// ErrBriefModelNotFound means the provider does not serve the configured model (BRIEF_MODEL).
	ErrBriefModelNotFound = errors.New("the ai provider does not serve the model")
	// ErrBriefProviderUnavailable means the provider gave no usable answer: down, unreachable or
	// refusing the request. A BriefRetryError is one that is only busy.
	ErrBriefProviderUnavailable = errors.New("the ai provider is unavailable")
	// ErrBriefPromptCut means the provider read only part of the prompt: its context window is
	// smaller than BRIEF_MAX_INPUT_BYTES. Trying again does not help; the operator changes one of them.
	ErrBriefPromptCut = errors.New("the ai provider read only part of the prompt")
	// ErrBriefNoCredits means the provider will not write briefs until someone pays: the account has no
	// credits left, or reached its spend limit. The key and the model are right, so no probe sees it.
	ErrBriefNoCredits = errors.New("the ai provider account has no credits or reached its spend limit")
	// ErrBriefDailyLimit means the reader used every generation of the day (BRIEF_DAILY_LIMIT_PER_USER).
	ErrBriefDailyLimit = errors.New("daily ai brief limit reached")
	// ErrBriefRepositoryDisabled means the repository's team turned briefs off for it.
	ErrBriefRepositoryDisabled = errors.New("ai briefs are turned off for this repository")
)

// BriefRetryError is a provider that is busy (an overload or a rate limit) and works again by itself.
// RetryAt is zero when the provider gave no time. It matches ErrBriefProviderUnavailable.
type BriefRetryError struct {
	RetryAt time.Time
	Detail  string
}

func (e *BriefRetryError) Error() string {
	if e.RetryAt.IsZero() {
		return fmt.Sprintf("%v: %s", ErrBriefProviderUnavailable, e.Detail)
	}
	return fmt.Sprintf("%v: %s, retry at %s", ErrBriefProviderUnavailable, e.Detail, e.RetryAt.UTC().Format(time.RFC3339))
}

func (e *BriefRetryError) Is(target error) bool { return target == ErrBriefProviderUnavailable }

// BriefCallTimeout bounds one call that writes a brief. A local model that thinks first takes
// minutes; it stays under the 300 s the panel's proxy waits for the whole request.
const BriefCallTimeout = 4 * time.Minute

// BriefProvider names an AI provider adapter.
type BriefProvider string

const (
	BriefProviderAnthropic BriefProvider = "anthropic"
	BriefProviderOpenAI    BriefProvider = "openai"
	BriefProviderOpenCode  BriefProvider = "opencode"
	BriefProviderGemini    BriefProvider = "gemini"
)

// BriefState is whether the configured provider can make briefs now, shared by every replica
// running the same settings.
type BriefState string

const (
	// BriefStateOff: no provider configured.
	BriefStateOff BriefState = "off"
	// BriefStateUnchecked: configured and statically valid, not probed yet.
	BriefStateUnchecked     BriefState = "unchecked"
	BriefStateReady         BriefState = "ready"
	BriefStateMisconfigured BriefState = "misconfigured"
	BriefStateKeyRefused    BriefState = "key_refused"
	BriefStateModelNotFound BriefState = "model_not_found"
	BriefStateUnreachable   BriefState = "unreachable"
)

// BriefStateOf is the provider state an error proves (ok false when the error says nothing about
// the provider's configuration, like a cancel).
func BriefStateOf(err error) (BriefState, bool) {
	switch {
	case err == nil:
		return BriefStateReady, true
	case errors.Is(err, ErrBriefNoCredits):
		return BriefStateReady, true // the settings are right, and credits may be back at any moment
	case errors.Is(err, ErrBriefKeyRefused):
		return BriefStateKeyRefused, true
	case errors.Is(err, ErrBriefModelNotFound):
		return BriefStateModelNotFound, true
	case errors.Is(err, ErrBriefMisconfigured):
		return BriefStateMisconfigured, true
	case errors.Is(err, ErrBriefProviderUnavailable):
		return BriefStateUnreachable, true
	}
	return "", false
}

// BriefProviderStatus is the provider status row of one configuration (its fingerprint): what the
// API shows at /api/v1/brief/status and the drawer names. It never holds the key, only its last
// four characters, and never the full base URL, only its host.
type BriefProviderStatus struct {
	Fingerprint string     `json:"-"`
	Provider    string     `json:"provider"`
	Model       string     `json:"model"`
	Host        string     `json:"host"`
	KeyHint     string     `json:"-"`
	State       BriefState `json:"state"`
	// Problems are codes (never text), phrased by the panel in both locales.
	Problems    []string  `json:"problems"`
	CheckedAt   time.Time `json:"checked_at"`
	NextCheckAt time.Time `json:"-"`
}

// BriefPrompt is what is sent to the provider: built only by service.BuildBriefPrompt (ADR-0018).
type BriefPrompt struct {
	System string
	User   string
	// MaxOutputTokens bounds the answer.
	MaxOutputTokens int
	// InputBytes is the size of System and User together; Trimmed is true when patches were cut to fit.
	InputBytes int
	Trimmed    bool
}

// BriefText is the provider's raw answer.
type BriefText struct {
	Text string
}

// BriefBody is a parsed brief: short plain-text lines per group, or Plain when the answer was not
// the asked-for JSON. No HTML or markdown from the model reaches the panel.
type BriefBody struct {
	Summary     []string `json:"summary"`
	YourFiles   []string `json:"your_files"`
	Risks       []string `json:"risks"`
	OpenThreads []string `json:"open_threads"`
	RuleChecks  []string `json:"rule_checks"`
	Questions   []string `json:"questions"`
	Plain       string   `json:"plain,omitempty"`
}

// BriefStatus is where a stored brief stands.
type BriefStatus string

const (
	BriefGenerating BriefStatus = "generating"
	BriefReady      BriefStatus = "ready"
	BriefFailed     BriefStatus = "failed"
)

// BriefKey is a brief's natural key: one brief per PR head, owned files and locale.
type BriefKey struct {
	PullRequestID  uint64
	HeadSHA        string
	OwnedFilesHash string
	Locale         string
}

// Brief is a stored brief (pr_briefs).
type Brief struct {
	BriefKey
	Status     BriefStatus
	Body       BriefBody
	Provider   string
	Model      string
	Host       string // where it was made; "" before it was recorded
	InputBytes int
	Trimmed    bool
	CreatedBy  string // login
	CreatedAt  time.Time
	// ErrorCode is the API code a failed generation ended with ("" otherwise).
	ErrorCode string
	RunID     string
	ClaimedAt time.Time
	// Kept: Status is generating, and the rest is still the ready brief this run would replace.
	Kept bool
}

// BriefOptout is a repository whose team turned briefs off.
type BriefOptout struct {
	RepositoryID uint64    `json:"-"`
	DisabledBy   string    `json:"disabled_by"`
	DisabledAt   time.Time `json:"disabled_at"`
}

// Brief activity (ADR-0011: published only on a real change).
const (
	EventBriefReady         = "pull_request.brief_ready"   // live hint: a generation ended (params: status: ready, failed or released)
	EventBriefStatusChanged = "brief.status_changed"       // the provider state moved (no repository: sent to everyone)
	EventBriefDisabled      = "repository.briefs_disabled" // timeline; actor: who turned briefs off
	EventBriefEnabled       = "repository.briefs_enabled"  // timeline; actor: who turned them back on
)

// ConversationComment is one comment of a PR's conversation (conversation tab or a review thread).
type ConversationComment struct {
	AuthorLogin string
	AuthorType  string // GraphQL __typename: User, Bot, ...
	Body        string
	CreatedAt   time.Time
}

// IsBot reports whether a GitHub App account wrote it.
func (c ConversationComment) IsBot() bool { return c.AuthorType == "Bot" }

// ConversationReview is a submitted review with its body.
type ConversationReview struct {
	AuthorLogin string
	AuthorType  string
	State       string // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED
	Body        string
	SubmittedAt time.Time
}

// ConversationThread is a review thread with its replies.
type ConversationThread struct {
	Path     string
	Line     int
	Resolved bool
	Outdated bool
	Comments []ConversationComment
}

// PullRequestConversation is what a brief reads of a PR live, in one GraphQL call with the reader's
// token. Nothing of it is stored.
type PullRequestConversation struct {
	Title       string
	Body        string
	AuthorLogin string
	BaseRef     string
	HeadRef     string
	HeadSHA     string
	Comments    []ConversationComment
	Reviews     []ConversationReview
	Threads     []ConversationThread
}

// BriefRuleFile is one of the repository's rule files (agent guidelines, PR template), read at the
// PR's base branch.
type BriefRuleFile struct {
	Path    string
	Content string
}

// IsBotReview reports whether a GitHub App account submitted the review.
func (r ConversationReview) IsBotReview() bool { return r.AuthorType == "Bot" }

// BriefErrorCode is the API code of a brief failure ("" when err is not one): the same code the
// HTTP layer sends, stored on a failed brief so the panel phrases it in the reader's language.
func BriefErrorCode(err error) string {
	var busy *BriefRetryError
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrBriefOff):
		return "brief_off"
	case errors.Is(err, ErrBriefMisconfigured):
		return "brief_misconfigured"
	case errors.Is(err, ErrBriefKeyRefused):
		return "brief_key_refused"
	case errors.Is(err, ErrBriefModelNotFound):
		return "brief_model_not_found"
	case errors.As(err, &busy):
		return "brief_provider_busy"
	case errors.Is(err, ErrBriefProviderUnavailable):
		return "brief_provider_unavailable"
	case errors.Is(err, ErrBriefPromptCut):
		return "brief_prompt_cut"
	case errors.Is(err, ErrBriefNoCredits):
		return "brief_no_credits"
	case errors.Is(err, ErrBriefDailyLimit):
		return "brief_daily_limit"
	case errors.Is(err, ErrBriefRepositoryDisabled):
		return "brief_repository_disabled"
	}
	return ""
}
