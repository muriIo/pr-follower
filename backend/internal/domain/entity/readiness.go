package entity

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
}

// ReviewActivity summarises a repository's stored reviews over a recent window (30 days).
type ReviewActivity struct {
	// AnyReview: at least one review was recorded on one of its PRs.
	AnyReview bool
	// BotReview: at least one of them was by a bot.
	BotReview bool
}
