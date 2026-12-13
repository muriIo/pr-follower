package service

import (
	"testing"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

func stateOf(t *testing.T, items []entity.ReadinessItem, key entity.ReadinessItemKey) entity.ReadinessItem {
	t.Helper()
	for _, it := range items {
		if it.Key == key {
			return it
		}
	}
	t.Fatalf("no item for %s", key)
	return entity.ReadinessItem{}
}

func TestReadinessCatalogOrderAndTemplates(t *testing.T) {
	want := []entity.ReadinessItemKey{
		entity.ReadinessCodeowners, entity.ReadinessBranchProtection, entity.ReadinessCIWorkflows,
		entity.ReadinessAgentGuidelines, entity.ReadinessReviewBot, entity.ReadinessPRTemplate,
		entity.ReadinessDependabotConfig, entity.ReadinessLinterConfig,
	}
	if len(ReadinessCatalog) != len(want) {
		t.Fatalf("catalog has %d items", len(ReadinessCatalog))
	}
	for i, d := range ReadinessCatalog {
		if d.Key != want[i] {
			t.Errorf("catalog[%d] = %s, want %s", i, d.Key, want[i])
		}
		hasTemplate := d.Template != ""
		wantTemplate := d.Key == entity.ReadinessAgentGuidelines || d.Key == entity.ReadinessPRTemplate || d.Key == entity.ReadinessDependabotConfig
		if hasTemplate != wantTemplate {
			t.Errorf("%s: template presence = %v", d.Key, hasTemplate)
		}
		if hasTemplate && d.SuggestedPath == "" {
			t.Errorf("%s: template without a suggested path", d.Key)
		}
	}
}

func TestEvaluateReadiness(t *testing.T) {
	prot := entity.BranchProtection{Known: true}
	cases := []struct {
		name      string
		paths     []string
		truncated bool
		key       entity.ReadinessItemKey
		state     entity.ReadinessState
		evidence  string
	}{
		{"codeowners root", []string{"CODEOWNERS"}, false, entity.ReadinessCodeowners, entity.ReadinessDone, "CODEOWNERS"},
		{"codeowners first sorted", []string{"docs/CODEOWNERS", ".github/CODEOWNERS"}, false, entity.ReadinessCodeowners, entity.ReadinessDone, ".github/CODEOWNERS"},
		{"codeowners missing", []string{"a.go"}, false, entity.ReadinessCodeowners, entity.ReadinessMissing, ""},
		{"codeowners empty tree", nil, false, entity.ReadinessCodeowners, entity.ReadinessMissing, ""},
		{"codeowners truncated may be in docs", []string{"a.go"}, true, entity.ReadinessCodeowners, entity.ReadinessUnknown, ""},
		{"codeowners truncated found", []string{".github/CODEOWNERS"}, true, entity.ReadinessCodeowners, entity.ReadinessDone, ".github/CODEOWNERS"},
		{"ci yml", []string{".github/workflows/ci.yml"}, false, entity.ReadinessCIWorkflows, entity.ReadinessDone, ".github/workflows/ci.yml"},
		{"ci yaml", []string{".github/workflows/ci.yaml"}, false, entity.ReadinessCIWorkflows, entity.ReadinessDone, ".github/workflows/ci.yaml"},
		{"ci nested ignored", []string{".github/workflows/sub/ci.yml"}, false, entity.ReadinessCIWorkflows, entity.ReadinessMissing, ""},
		{"ci non yaml ignored", []string{".github/workflows/README.md"}, false, entity.ReadinessCIWorkflows, entity.ReadinessMissing, ""},
		{"ci truncated listed dir", nil, true, entity.ReadinessCIWorkflows, entity.ReadinessMissing, ""},
		{"agents claude", []string{"CLAUDE.md"}, false, entity.ReadinessAgentGuidelines, entity.ReadinessDone, "CLAUDE.md"},
		{"agents copilot", []string{".github/copilot-instructions.md"}, false, entity.ReadinessAgentGuidelines, entity.ReadinessDone, ".github/copilot-instructions.md"},
		{"agents subdir ignored", []string{"sub/AGENTS.md"}, false, entity.ReadinessAgentGuidelines, entity.ReadinessMissing, ""},
		{"agents truncated listed", nil, true, entity.ReadinessAgentGuidelines, entity.ReadinessMissing, ""},
		{"pr template case", []string{".github/Pull_Request_Template.md"}, false, entity.ReadinessPRTemplate, entity.ReadinessDone, ".github/Pull_Request_Template.md"},
		{"pr template docs", []string{"docs/pull_request_template.md"}, false, entity.ReadinessPRTemplate, entity.ReadinessDone, "docs/pull_request_template.md"},
		{"pr template dir", []string{".github/pull_request_template/bug.md"}, false, entity.ReadinessPRTemplate, entity.ReadinessDone, ".github/pull_request_template/bug.md"},
		{"pr template wrong place", []string{"src/pull_request_template.md"}, false, entity.ReadinessPRTemplate, entity.ReadinessMissing, ""},
		{"pr template truncated", nil, true, entity.ReadinessPRTemplate, entity.ReadinessUnknown, ""},
		{"dependabot done", []string{".github/dependabot.yaml"}, false, entity.ReadinessDependabotConfig, entity.ReadinessDone, ".github/dependabot.yaml"},
		{"dependabot missing with manifest", []string{"web/package.json"}, false, entity.ReadinessDependabotConfig, entity.ReadinessMissing, ""},
		{"dependabot missing with csproj", []string{"x/App.csproj"}, false, entity.ReadinessDependabotConfig, entity.ReadinessMissing, ""},
		{"dependabot missing with workflow", []string{".github/workflows/ci.yml"}, false, entity.ReadinessDependabotConfig, entity.ReadinessMissing, ""},
		{"dependabot not applicable", []string{"README.md"}, false, entity.ReadinessDependabotConfig, entity.ReadinessNotApplicable, ""},
		{"dependabot empty tree", nil, false, entity.ReadinessDependabotConfig, entity.ReadinessNotApplicable, ""},
		{"dependabot truncated unproven", []string{"README.md"}, true, entity.ReadinessDependabotConfig, entity.ReadinessUnknown, ""},
		{"dependabot truncated proven", []string{"go.mod"}, true, entity.ReadinessDependabotConfig, entity.ReadinessMissing, ""},
		{"linter no stack", []string{"README.md"}, false, entity.ReadinessLinterConfig, entity.ReadinessNotApplicable, ""},
		{"linter empty tree", nil, false, entity.ReadinessLinterConfig, entity.ReadinessNotApplicable, ""},
		{"linter js missing", []string{"package.json"}, false, entity.ReadinessLinterConfig, entity.ReadinessMissing, ""},
		{"linter js eslint flat", []string{"package.json", "eslint.config.mjs"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, "eslint.config.mjs"},
		{"linter js eslintrc ext", []string{"web/package.json", "web/.eslintrc.json"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, "web/.eslintrc.json"},
		{"linter bad eslint ext", []string{"package.json", "eslint.config.json"}, false, entity.ReadinessLinterConfig, entity.ReadinessMissing, ""},
		{"linter go", []string{"go.mod", "backend/.golangci.yml"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, "backend/.golangci.yml"},
		{"linter every stack needed", []string{"go.mod", ".golangci.yml", "package.json"}, false, entity.ReadinessLinterConfig, entity.ReadinessMissing, ""},
		{"linter every stack covered", []string{"go.mod", ".golangci.yml", "package.json", "biome.json"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, ".golangci.yml"},
		{"linter python", []string{"requirements.txt", ".flake8"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, ".flake8"},
		{"linter config of other stack does not count", []string{"go.mod", "ruff.toml"}, false, entity.ReadinessLinterConfig, entity.ReadinessMissing, ""},
		{"linter truncated no stack", []string{"README.md"}, true, entity.ReadinessLinterConfig, entity.ReadinessUnknown, ""},
		{"linter truncated gap", []string{"package.json"}, true, entity.ReadinessLinterConfig, entity.ReadinessUnknown, ""},
		{"linter truncated covered", []string{"package.json", "biome.jsonc"}, true, entity.ReadinessLinterConfig, entity.ReadinessDone, "biome.jsonc"},
		{"linter evidence ignores other stacks' configs", []string{".eslintrc", "go.mod", "zz/.golangci.yml"}, false, entity.ReadinessLinterConfig, entity.ReadinessDone, "zz/.golangci.yml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := EvaluateReadiness(entity.RepositoryTree{Paths: tc.paths, Truncated: tc.truncated}, prot, entity.ReviewActivity{})
			got := stateOf(t, items, tc.key)
			if got.State != tc.state || got.EvidencePath != tc.evidence {
				t.Errorf("got %s %q, want %s %q", got.State, got.EvidencePath, tc.state, tc.evidence)
			}
		})
	}
}

func TestEvaluateReadinessOrderAndInputUntouched(t *testing.T) {
	paths := []string{"z.go", "CODEOWNERS", "AGENTS.md"}
	items := EvaluateReadiness(entity.RepositoryTree{Paths: paths}, entity.BranchProtection{}, entity.ReviewActivity{})
	if len(items) != len(ReadinessCatalog) {
		t.Fatalf("got %d items", len(items))
	}
	for i, it := range items {
		if it.Key != ReadinessCatalog[i].Key {
			t.Errorf("item %d = %s", i, it.Key)
		}
	}
	if paths[0] != "z.go" {
		t.Error("input paths were reordered")
	}
}

func TestEvaluateReadinessProtectionAndBot(t *testing.T) {
	tests := []struct {
		name string
		prot entity.BranchProtection
		act  entity.ReviewActivity
		bp   entity.ReadinessState
		bot  entity.ReadinessState
	}{
		{"unknown protection, no reviews", entity.BranchProtection{}, entity.ReviewActivity{}, entity.ReadinessUnknown, entity.ReadinessUnknown},
		{"protected, bot review", entity.BranchProtection{Known: true, Protected: true}, entity.ReviewActivity{AnyReview: true, BotReview: true}, entity.ReadinessDone, entity.ReadinessDone},
		{"unprotected, human reviews", entity.BranchProtection{Known: true}, entity.ReviewActivity{AnyReview: true}, entity.ReadinessMissing, entity.ReadinessMissing},
		{"Protected without Known is unknown", entity.BranchProtection{Protected: true}, entity.ReviewActivity{BotReview: true}, entity.ReadinessUnknown, entity.ReadinessDone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			items := EvaluateReadiness(entity.RepositoryTree{}, tc.prot, tc.act)
			if got := stateOf(t, items, entity.ReadinessBranchProtection).State; got != tc.bp {
				t.Errorf("branch_protection = %s", got)
			}
			if got := stateOf(t, items, entity.ReadinessReviewBot).State; got != tc.bot {
				t.Errorf("review_bot = %s", got)
			}
		})
	}
}

func TestReadinessCounts(t *testing.T) {
	items := []entity.ReadinessItem{
		{Key: entity.ReadinessCodeowners, State: entity.ReadinessDone},
		{Key: entity.ReadinessBranchProtection, State: entity.ReadinessMissing},
		{Key: entity.ReadinessCIWorkflows, State: entity.ReadinessUnknown},
		{Key: entity.ReadinessAgentGuidelines, State: entity.ReadinessNotApplicable},
		{Key: entity.ReadinessPRTemplate, State: entity.ReadinessMissing},
		{Key: entity.ReadinessDependabotConfig, State: entity.ReadinessDone},
		{Key: entity.ReadinessLinterConfig, State: entity.ReadinessUnknown},
	}
	done, applicable, unknown := ReadinessCounts(items, map[entity.ReadinessItemKey]bool{
		entity.ReadinessPRTemplate:   true,
		entity.ReadinessLinterConfig: true,
	})
	if done != 2 || applicable != 3 || unknown != 1 {
		t.Errorf("got done=%d applicable=%d unknown=%d, want 2 3 1", done, applicable, unknown)
	}
	if d, a, u := ReadinessCounts(nil, nil); d != 0 || a != 0 || u != 0 {
		t.Errorf("empty = %d %d %d", d, a, u)
	}
}
