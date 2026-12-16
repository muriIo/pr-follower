package adrcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// briefAdapters is the only place company code may leave the deployment to an AI provider (ADR-0018).
var briefAdapters = filepath.Join("backend", "internal", "adapter", "briefmodel")

// aiProviderHosts are AI providers' API hosts; aiSDKImports their SDKs' import path prefixes.
var (
	aiProviderHosts = []string{
		"api.anthropic.com", "api.openai.com", "opencode.ai", "generativelanguage.googleapis.com",
		"aiplatform.googleapis.com", "openai.azure.com", "api.mistral.ai", "api.cohere.com",
	}
	aiSDKImports = []string{
		"github.com/anthropics/", "github.com/openai/", "github.com/sashabaranov/go-openai",
		"google.golang.org/genai", "github.com/google/generative-ai-go", "github.com/tmc/langchaingo",
	}
	// briefProbeOutcomes are the probe outcomes every adapter's tests must cover.
	briefProbeOutcomes = []string{"ErrBriefKeyRefused", "ErrBriefModelNotFound", "ErrBriefProviderUnavailable"}
	// briefAPICodes are the codes the API sends for brief failures; the SPA must know each one.
	briefAPICodes = []string{
		"brief_off", "brief_misconfigured", "brief_key_refused", "brief_model_not_found",
		"brief_provider_unavailable", "brief_provider_busy", "brief_prompt_cut", "brief_no_credits", "brief_daily_limit", "brief_repository_disabled",
	}
)

// validateADR0018CodeLeavesOnlyToTheProvider checks that AI provider hosts and SDKs appear only
// in the provider adapters, that prompts are built only by the prompt builder, that every adapter
// probes, tests each probe outcome and classifies its errors, that the SPA knows every brief code,
// and that the brief settings check cannot fail the server.
func validateADR0018CodeLeavesOnlyToTheProvider(repoRoot string, report *ValidationReport) {
	backend := filepath.Join(repoRoot, "backend")
	promptBuilder := filepath.Join("backend", "internal", "domain", "service") + string(filepath.Separator)
	_ = filepath.WalkDir(backend, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "sqlcgen" || d.Name() == "adrcheck" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel := relPath(repoRoot, path)
		inAdapters := strings.HasPrefix(filepath.FromSlash(rel), briefAdapters+string(filepath.Separator))
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return nil
		}
		if !inAdapters {
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				for _, sdk := range aiSDKImports {
					if strings.HasPrefix(p, sdk) {
						report.Violations = append(report.Violations, fmt.Sprintf(
							"ADR-0018: %s imports AI SDK %q; only %s may talk to an AI provider", rel, p, filepath.ToSlash(briefAdapters)))
					}
				}
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.BasicLit:
				if node.Kind != token.STRING || inAdapters {
					return true
				}
				for _, host := range aiProviderHosts {
					if strings.Contains(node.Value, host) {
						report.Violations = append(report.Violations, fmt.Sprintf(
							"ADR-0018: %s names AI provider host %s; provider hosts live only in %s", rel, host, filepath.ToSlash(briefAdapters)))
					}
				}
			case *ast.CompositeLit:
				if isBriefPrompt(node.Type) && len(node.Elts) > 0 && !strings.HasPrefix(filepath.FromSlash(rel), promptBuilder) {
					report.Violations = append(report.Violations, fmt.Sprintf(
						"ADR-0018: %s builds a BriefPrompt; only service.BuildBriefPrompt decides what is sent", rel))
				}
			case *ast.FuncDecl:
				if node.Name.Name == "CheckBriefSettings" && node.Type.Results != nil {
					for _, res := range node.Type.Results.List {
						if id, ok := res.Type.(*ast.Ident); ok && id.Name == "error" {
							report.Violations = append(report.Violations,
								"ADR-0018: CheckBriefSettings returns an error; a wrong brief setting turns briefs off and never stops the server")
						}
					}
				}
			}
			return true
		})
		return nil
	})

	validateADR0018Adapters(repoRoot, report)
	validateADR0018BriefCodes(repoRoot, report)
}

func isBriefPrompt(expr ast.Expr) bool {
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		return t.Sel.Name == "BriefPrompt"
	case *ast.Ident:
		return t.Name == "BriefPrompt"
	}
	return false
}

func validateADR0018Adapters(repoRoot string, report *ValidationReport) {
	dir := filepath.Join(repoRoot, briefAdapters)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pkg := filepath.Join(dir, entry.Name())
		relPkg := relPath(repoRoot, pkg)
		hasProbe := false
		var tests strings.Builder
		files, _ := filepath.Glob(filepath.Join(pkg, "*.go"))
		for _, path := range files {
			src, readErr := os.ReadFile(path)
			if readErr != nil {
				continue
			}
			if strings.HasSuffix(path, "_test.go") {
				tests.Write(src)
				continue
			}
			fset := token.NewFileSet()
			file, parseErr := parser.ParseFile(fset, path, src, 0)
			if parseErr != nil {
				continue
			}
			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.FuncDecl:
					if node.Recv != nil && node.Name.Name == "Probe" {
						hasProbe = true
					}
				case *ast.CallExpr:
					unclassified := isSelector(node.Fun, "errors", "New")
					if isSelector(node.Fun, "fmt", "Errorf") && len(node.Args) > 0 {
						format, isLit := node.Args[0].(*ast.BasicLit)
						unclassified = isLit && !strings.Contains(format.Value, "%w")
					}
					if unclassified {
						report.Violations = append(report.Violations, fmt.Sprintf(
							"ADR-0018: %s:%d builds a provider error without a brief kind; wrap an entity.ErrBrief* with %%w",
							relPath(repoRoot, path), fset.Position(node.Pos()).Line))
					}
				}
				return true
			})
		}
		if !hasProbe {
			report.Violations = append(report.Violations, fmt.Sprintf(
				"ADR-0018: provider adapter %s has no Probe method; every provider proves its key and model without spending tokens", relPkg))
		}
		testSrc := tests.String()
		if !strings.Contains(testSrc, "Probe") {
			report.Violations = append(report.Violations, fmt.Sprintf("ADR-0018: provider adapter %s has no probe test", relPkg))
		}
		for _, outcome := range briefProbeOutcomes {
			if !strings.Contains(testSrc, outcome) {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"ADR-0018: provider adapter %s has no probe test for %s", relPkg, outcome))
			}
		}
	}
}

func validateADR0018BriefCodes(repoRoot string, report *ValidationReport) {
	if _, err := os.Stat(filepath.Join(repoRoot, briefAdapters)); err != nil {
		return
	}
	modelsPath := filepath.Join(repoRoot, "frontend", "src", "app", "domain", "models", "action-error.models.ts")
	models, err := os.ReadFile(modelsPath)
	if err != nil {
		return
	}
	known := map[string]bool{}
	if m := knownCodesList.FindSubmatch(models); m != nil {
		for _, q := range quotedCode.FindAllSubmatch(m[1], -1) {
			known[string(q[1])] = true
		}
	}
	for _, code := range briefAPICodes {
		if !known[code] {
			report.Violations = append(report.Violations, fmt.Sprintf(
				"ADR-0018: brief code %q is not in KNOWN_CODES in %s", code, relPath(repoRoot, modelsPath)))
		}
	}
}
