package service

import "testing"

func TestTouchesReadiness(t *testing.T) {
	t.Parallel()
	touching := []string{
		"CODEOWNERS", ".github/CODEOWNERS", "docs/CODEOWNERS",
		"AGENTS.md", "CLAUDE.md", ".github/copilot-instructions.md", ".cursorrules",
		".github/workflows/ci.yml", ".github/workflows/release.yaml",
		".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE/bug.md", "docs/pull_request_template.md",
		".github/dependabot.yml", ".github/dependabot.yaml",
		"package.json", "web/package.json", "go.mod", "backend/go.mod", "svc/App.csproj", "Dockerfile",
		"requirements.txt", "setup.py",
		".eslintrc.json", "web/eslint.config.mjs", "biome.json", ".golangci.yml", "svc/.golangci.yaml", "ruff.toml", ".flake8",
		"/CODEOWNERS", // a leading slash is tolerated, like IsCodeownersPath
	}
	for _, p := range touching {
		if !TouchesReadiness([]string{"README.md", p}) {
			t.Errorf("%q can change a catalog item", p)
		}
	}
	for _, p := range []string{
		"README.md", "src/app.ts", "internal/a.go", "src/CODEOWNERS", ".github/workflows/notes.txt",
		".github/workflows/sub/ci.yml", "docs/AGENTS.md", "eslint.config.json",
	} {
		if TouchesReadiness([]string{p}) {
			t.Errorf("%q cannot change a catalog item", p)
		}
	}
	if TouchesReadiness(nil) {
		t.Error("no paths touch nothing")
	}
}
