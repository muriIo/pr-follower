package service

import (
	"path"
	"slices"
	"strings"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// ReadinessDefinition describes one checklist item: what it is, what "Criar no GitHub" would
// create for it and where to read about it. The finding itself comes from EvaluateReadiness.
type ReadinessDefinition struct {
	Key entity.ReadinessItemKey
	// SuggestedPath is the file "Criar no GitHub" creates; empty when the item is not one file.
	SuggestedPath string
	// Template is the starter content for SuggestedPath; empty when none is offered.
	Template string
	// DocsURL is the GitHub documentation page the SPA links to.
	DocsURL string
}

const agentGuidelinesTemplate = `# AGENTS.md

TODO: describe the project in one paragraph.

## Build and test

TODO: commands to build, lint and test.

## Conventions

TODO: code style, branching and review rules agents must follow.
`

const prTemplateTemplate = `## What changed

TODO: summarise the change.

## Why

TODO: link the issue or explain the motivation.

## How to test

TODO: steps a reviewer can follow.
`

const dependabotTemplate = `version: 2
updates:
  - package-ecosystem: "TODO" # e.g. npm, gomod, pip, docker, github-actions
    directory: "/"
    schedule:
      interval: "weekly"
`

// ReadinessCatalog lists the checklist items in order of impact. Having one ordered catalog keeps
// the evaluation, the ring and the SPA list in the same order without each sorting on its own.
var ReadinessCatalog = []ReadinessDefinition{
	{
		Key:           entity.ReadinessCodeowners,
		SuggestedPath: ".github/CODEOWNERS",
		DocsURL:       "https://docs.github.com/en/repositories/managing-your-repositorys-settings-and-features/customizing-your-repository/about-code-owners",
	},
	{
		Key:     entity.ReadinessBranchProtection,
		DocsURL: "https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches",
	},
	{
		Key:     entity.ReadinessCIWorkflows,
		DocsURL: "https://docs.github.com/en/actions/get-started/quickstart",
	},
	{
		Key:           entity.ReadinessAgentGuidelines,
		SuggestedPath: "AGENTS.md",
		Template:      agentGuidelinesTemplate,
		DocsURL:       "https://agents.md",
	},
	{
		Key:     entity.ReadinessReviewBot,
		DocsURL: "https://docs.github.com/en/copilot/how-tos/use-copilot-agents/use-code-review",
	},
	{
		Key:           entity.ReadinessPRTemplate,
		SuggestedPath: ".github/pull_request_template.md",
		Template:      prTemplateTemplate,
		DocsURL:       "https://docs.github.com/en/communities/using-templates-to-encourage-useful-issues-and-pull-requests/creating-a-pull-request-template-for-your-repository",
	},
	{
		Key:           entity.ReadinessDependabotConfig,
		SuggestedPath: ".github/dependabot.yml",
		Template:      dependabotTemplate,
		DocsURL:       "https://docs.github.com/en/code-security/how-tos/secure-your-supply-chain/secure-your-dependencies/configure-version-updates",
	},
	{
		Key:     entity.ReadinessLinterConfig,
		DocsURL: "https://docs.github.com/en/actions/tutorials/create-an-example-workflow",
	},
}

var (
	codeownersFiles = []string{"CODEOWNERS", ".github/CODEOWNERS", "docs/CODEOWNERS"}
	agentFiles      = []string{"AGENTS.md", "CLAUDE.md", ".github/copilot-instructions.md", ".cursorrules"}
	dependabotFiles = []string{".github/dependabot.yml", ".github/dependabot.yaml"}

	// dependabotManifests are the basenames Dependabot can update (*.csproj is handled apart).
	dependabotManifests = []string{
		"package.json", "go.mod", "requirements.txt", "pyproject.toml", "Pipfile", "Gemfile",
		"pom.xml", "build.gradle", "build.gradle.kts", "composer.json", "Cargo.toml", "Dockerfile",
	}
)

// lintStack is a language stack, found by its manifests, and the linter configs that serve it.
type lintStack struct {
	manifests func(base string) bool
	configs   func(base string) bool
}

var lintStacks = []lintStack{
	{ // JS/TS
		manifests: func(b string) bool { return b == "package.json" },
		configs: func(b string) bool {
			if b == ".eslintrc" || b == "biome.json" || b == "biome.jsonc" || b == ".oxlintrc.json" ||
				strings.HasPrefix(b, ".eslintrc.") {
				return true
			}
			if ext, ok := strings.CutPrefix(b, "eslint.config."); ok {
				return slices.Contains([]string{"js", "mjs", "cjs", "ts", "mts", "cts"}, ext)
			}
			return false
		},
	},
	{ // Go
		manifests: func(b string) bool { return b == "go.mod" },
		configs: func(b string) bool {
			return slices.Contains([]string{".golangci.yml", ".golangci.yaml", ".golangci.toml", ".golangci.json"}, b)
		},
	},
	{ // Python
		manifests: func(b string) bool {
			return slices.Contains([]string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile"}, b)
		},
		configs: func(b string) bool {
			return slices.Contains([]string{"ruff.toml", ".ruff.toml", ".flake8", ".pylintrc", "pylintrc"}, b)
		},
	},
}

// EvaluateReadiness finds, for every catalog item, whether the repository has it, from the file
// tree, the default branch's protection and the stored reviews. It is pure so the rules live in
// one tested place. A truncated tree never turns into "missing" for something that could sit
// outside the directories still listed: that is "unknown", so a big repository is not nagged
// about files it may well have.
func EvaluateReadiness(tree entity.RepositoryTree, protection entity.BranchProtection, activity entity.ReviewActivity) []entity.ReadinessItem {
	paths := slices.Clone(tree.Paths)
	slices.Sort(paths)
	items := make([]entity.ReadinessItem, 0, len(ReadinessCatalog))
	for _, def := range ReadinessCatalog {
		item := entity.ReadinessItem{Key: def.Key}
		switch def.Key {
		case entity.ReadinessCodeowners:
			// docs/ is outside the fallback listing.
			item = fileItem(def.Key, paths, tree.Truncated, true, exactMatcher(codeownersFiles))
		case entity.ReadinessBranchProtection:
			switch {
			case !protection.Known:
				item.State = entity.ReadinessUnknown
			case protection.Protected:
				item.State = entity.ReadinessDone
			default:
				item.State = entity.ReadinessMissing
			}
		case entity.ReadinessCIWorkflows:
			item = fileItem(def.Key, paths, tree.Truncated, false, isWorkflowFile)
		case entity.ReadinessAgentGuidelines:
			item = fileItem(def.Key, paths, tree.Truncated, false, exactMatcher(agentFiles))
		case entity.ReadinessReviewBot:
			switch {
			case activity.BotReview:
				item.State = entity.ReadinessDone
			case activity.AnyReview:
				item.State = entity.ReadinessMissing
			default:
				item.State = entity.ReadinessUnknown
			}
		case entity.ReadinessPRTemplate:
			item = fileItem(def.Key, paths, tree.Truncated, true, isPRTemplate)
		case entity.ReadinessDependabotConfig:
			item = dependabotItem(paths, tree.Truncated)
		case entity.ReadinessLinterConfig:
			item = linterItem(paths, tree.Truncated)
		}
		items = append(items, item)
	}
	return items
}

// fileItem is done at the first (sorted) path the matcher accepts. Not found is missing, or
// unknown when the tree is truncated and the item may live outside the listed directories.
func fileItem(key entity.ReadinessItemKey, sorted []string, truncated, outsideFallback bool, match func(string) bool) entity.ReadinessItem {
	for _, p := range sorted {
		if match(p) {
			return entity.ReadinessItem{Key: key, State: entity.ReadinessDone, EvidencePath: p}
		}
	}
	if truncated && outsideFallback {
		return entity.ReadinessItem{Key: key, State: entity.ReadinessUnknown}
	}
	return entity.ReadinessItem{Key: key, State: entity.ReadinessMissing}
}

func exactMatcher(files []string) func(string) bool {
	return func(p string) bool { return slices.Contains(files, p) }
}

func isWorkflowFile(p string) bool {
	dir, base := path.Split(p)
	return dir == ".github/workflows/" && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

func isPRTemplate(p string) bool {
	dir, base := path.Split(p)
	if strings.EqualFold(base, "pull_request_template.md") {
		return dir == "" || dir == "docs/" || dir == ".github/"
	}
	return strings.EqualFold(dir, ".github/PULL_REQUEST_TEMPLATE/")
}

func dependabotItem(sorted []string, truncated bool) entity.ReadinessItem {
	key := entity.ReadinessDependabotConfig
	if item := fileItem(key, sorted, truncated, false, exactMatcher(dependabotFiles)); item.State == entity.ReadinessDone {
		return item
	}
	for _, p := range sorted {
		base := path.Base(p)
		if isWorkflowFile(p) || slices.Contains(dependabotManifests, base) || strings.HasSuffix(base, ".csproj") {
			return entity.ReadinessItem{Key: key, State: entity.ReadinessMissing}
		}
	}
	if truncated {
		// A manifest in a directory that was not listed would make it applicable.
		return entity.ReadinessItem{Key: key, State: entity.ReadinessUnknown}
	}
	return entity.ReadinessItem{Key: key, State: entity.ReadinessNotApplicable}
}

func linterItem(sorted []string, truncated bool) entity.ReadinessItem {
	key := entity.ReadinessLinterConfig
	detected := make([]bool, len(lintStacks))
	covered := make([]bool, len(lintStacks))
	anyStack := false
	for _, p := range sorted {
		base := path.Base(p)
		for i, s := range lintStacks {
			if s.manifests(base) {
				detected[i], anyStack = true, true
			}
			if s.configs(base) {
				covered[i] = true
			}
		}
	}
	// The evidence is a config of a stack the repository uses, never a stray one of another stack.
	evidence := ""
	for _, p := range sorted {
		for i, s := range lintStacks {
			if evidence == "" && detected[i] && s.configs(path.Base(p)) {
				evidence = p
			}
		}
	}
	if !anyStack {
		if truncated {
			return entity.ReadinessItem{Key: key, State: entity.ReadinessUnknown}
		}
		return entity.ReadinessItem{Key: key, State: entity.ReadinessNotApplicable}
	}
	for i := range lintStacks {
		if detected[i] && !covered[i] {
			if truncated {
				return entity.ReadinessItem{Key: key, State: entity.ReadinessUnknown}
			}
			return entity.ReadinessItem{Key: key, State: entity.ReadinessMissing}
		}
	}
	return entity.ReadinessItem{Key: key, State: entity.ReadinessDone, EvidencePath: evidence}
}

// ReadinessCounts feeds the progress ring. What the team dismissed and what does not apply are
// left out entirely, so neither helps nor hurts the score; unknown items are reported apart
// instead of counting as missing, so the ring never claims a gap nobody verified.
func ReadinessCounts(items []entity.ReadinessItem, dismissed map[entity.ReadinessItemKey]bool) (done, applicable, unknown int) {
	for _, it := range items {
		if dismissed[it.Key] || it.State == entity.ReadinessNotApplicable {
			continue
		}
		switch it.State {
		case entity.ReadinessUnknown:
			unknown++
		case entity.ReadinessDone:
			done++
			applicable++
		case entity.ReadinessMissing:
			applicable++
		}
	}
	return done, applicable, unknown
}
