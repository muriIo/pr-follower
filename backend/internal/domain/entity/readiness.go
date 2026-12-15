package entity

import "time"

// Repository readiness (docs/implementation-plan.md §6): what makes review work in a repository,
// found from its file tree, its default branch's protection and the reviews already stored.

// ReadinessItemKey names one item of the readiness checklist. The keys are stable: they are stored,
// sent to the SPA and used in i18n keys (readiness.item.<key>.*).
type ReadinessItemKey string

// The checklist's items, in order of impact (ReadinessCatalog keeps this order).
const (
	ReadinessCodeowners       ReadinessItemKey = "codeowners"
	ReadinessBranchProtection ReadinessItemKey = "branch_protection"
	ReadinessCIWorkflows      ReadinessItemKey = "ci_workflows"
	ReadinessAgentGuidelines  ReadinessItemKey = "agent_guidelines"
	ReadinessReviewBot        ReadinessItemKey = "review_bot"
	ReadinessPRTemplate       ReadinessItemKey = "pr_template"
	ReadinessDependabotConfig ReadinessItemKey = "dependabot_config"
	ReadinessLinterConfig     ReadinessItemKey = "linter_config"
)

// ReadinessState is what was found for one item. Dismissal ("não se aplica") is the team's choice,
// stored apart, never a state: a recheck reports what GitHub has, whatever the team decided.
type ReadinessState string

const (
	ReadinessDone    ReadinessState = "done"
	ReadinessMissing ReadinessState = "missing"
	// ReadinessUnknown: it could not be told (a truncated tree, a refused read, nothing to judge
	// from). Never guessed as missing.
	ReadinessUnknown ReadinessState = "unknown"
	// ReadinessNotApplicable: the item does not concern this repository (dependabot.yml without a
	// package manifest, a linter for a stack the repository does not use). Left out of the ring.
	ReadinessNotApplicable ReadinessState = "not_applicable"
)

// ReadinessItem is one item's finding.
type ReadinessItem struct {
	Key   ReadinessItemKey
	State ReadinessState
	// EvidencePath is the file that made the item done (e.g. ".github/CODEOWNERS"); empty otherwise.
	EvidencePath string
}

// RepositoryTree is the list of file paths on a repository's default branch, read in one call.
type RepositoryTree struct {
	// SHA is the commit (or tree) the paths were read at.
	SHA string
	// Paths are slash-separated file paths relative to the repository root, without a leading slash.
	Paths []string
	// Truncated means GitHub cut the recursive listing short: Paths then hold only the directories
	// in ReadinessFallbackDirs, listed one by one, and anything deeper is not known.
	Truncated bool
}

// ReadinessFallbackDirs are the directories listed (non-recursively) when the recursive tree is
// truncated. "" is the repository root.
var ReadinessFallbackDirs = []string{"", ".github", ".github/workflows", ".github/PULL_REQUEST_TEMPLATE"}

// BranchProtection says whether pull requests are required to change a branch.
type BranchProtection struct {
	// Protected is true when classic branch protection is on, or an active ruleset requires a
	// pull request on the branch.
	Protected bool
	// Known is false when GitHub refused to tell (missing permission): the item is then unknown.
	Known bool
	// HeadSHA is the branch's head commit, read in the same call ("" when the branch could not be
	// read). A check compares it with ReadinessCheck.CheckedSHA to skip re-reading the tree.
	HeadSHA string
}

// ReviewActivity summarises a repository's stored reviews over a recent window (30 days).
type ReviewActivity struct {
	// AnyReview: at least one review was recorded on one of its PRs.
	AnyReview bool
	// BotReview: at least one of them was by a bot.
	BotReview bool
}

// ReadinessCheckStatus is where a repository's readiness check stands in the queue
// (repository_readiness_checks.status). The SPA shows pending and checking alike ("verificando…").
type ReadinessCheckStatus string

const (
	ReadinessCheckPending  ReadinessCheckStatus = "pending"
	ReadinessCheckChecking ReadinessCheckStatus = "checking"
	ReadinessCheckDone     ReadinessCheckStatus = "done"
	ReadinessCheckFailed   ReadinessCheckStatus = "failed"
)

// ReadinessCheck is one repository's row in the check queue: its status, the freshness clock and
// who asked for the check last.
type ReadinessCheck struct {
	RepositoryID uint64
	Status       ReadinessCheckStatus
	Attempts     int
	ClaimedAt    time.Time // zero when never claimed
	FinishedAt   time.Time // zero when never finished
	// CheckedSHA is the default branch's head commit the file items were read at: a check whose
	// branch head is still CheckedSHA reuses them and reads only the protection.
	CheckedSHA          string
	ProtectionCheckedAt time.Time // zero when never read
	// ErrorCode is the ADR-0013 code of the last failure ("" unless Status is failed).
	ErrorCode string
	// TriggerLogin is who caused the queued check (the pusher, the user who asked); "" when nobody
	// in particular (a sync, the backfill). Timeline events of the check credit them.
	TriggerLogin string
}

// ReadinessDismissal is an item the team marked "não se aplica" for a repository.
type ReadinessDismissal struct {
	RepositoryID      uint64
	ItemKey           ReadinessItemKey
	DismissedByUserID uint64 // 0 when that user no longer exists
	DismissedByLogin  string
	DismissedAt       time.Time
}

// ReadinessChange is an item whose stored state changed in a save: what the timeline and the live
// stream announce (ADR-0011: nothing changed, nothing announced). From is "" for an item seen for
// the first time.
type ReadinessChange struct {
	Key          ReadinessItemKey
	From         ReadinessState
	To           ReadinessState
	EvidencePath string
}

// ReadinessSummary is what the workspace snapshot carries per repository: enough to draw the ring.
// The item list itself is fetched when the card flips.
type ReadinessSummary struct {
	Done       int                  `json:"done"`
	Applicable int                  `json:"applicable"`
	Unknown    int                  `json:"unknown"`
	Status     ReadinessCheckStatus `json:"status"`
	// ErrorCode is set when Status is failed (the SPA shows actions.error.<code>).
	ErrorCode string `json:"error_code,omitempty"`
}

// Activity event types of the readiness checklist. Status and update events feed the live stream
// only (the SPA's timeline does not list them); the item events are the timeline's.
const (
	EventReadinessStatus       = "repository.readiness_status"  // the check's status changed
	EventReadinessUpdated      = "repository.readiness_updated" // stored item states changed
	EventReadinessItemDone     = "readiness.item_done"          // params: item, path; actor: TriggerLogin
	EventReadinessItemMissing  = "readiness.item_missing"       // params: item; was done, now missing
	EventReadinessItemDismiss  = "readiness.item_dismissed"     // params: item; actor: who dismissed
	EventReadinessItemRestored = "readiness.item_restored"      // params: item; actor: who undid it
)
