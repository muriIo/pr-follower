package adrcheck

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ValidationReport summarizes the checked ADRs and any violations discovered.
type ValidationReport struct {
	CheckedADRs []string
	Violations  []string
}

var requiredADRSections = []string{
	"# ADR-",
	"## Status",
	"## Context",
	"## Decision",
	"## Consequences",
	"## Compliance & Automated Gate",
}

// ValidateRepository runs all automated Architecture Decision Record compliance checks
// against the given monorepo root directory.
func ValidateRepository(repoRoot string) (*ValidationReport, error) {
	report := &ValidationReport{}

	validateADRCatalog(repoRoot, report)
	validateADR0001CleanArchitecture(repoRoot, report)
	validateADR0002StrictTDD(repoRoot, report)
	validateADR0003And0004GoModAndMigrations(repoRoot, report)
	validateADR0005ZeroClone(repoRoot, report)
	validateADR0007CooperativeCancellation(repoRoot, report)
	validateADR0008And0009FrontendIfPresent(repoRoot, report)
	validateADR0010GitHubOnlyIdentity(repoRoot, report)
	validateADR0011IdempotentIntegrations(repoRoot, report)
	validateADR0012ReplicaSharedState(repoRoot, report)
	validateADR0013AcknowledgedGitHubFailures(repoRoot, report)
	validateADR0014StaticLandingPage(repoRoot, report)
	validateADR0015OrgAllowlistedSignIn(repoRoot, report)
	validateADR0016LockedMigrations(repoRoot, report)
	validateADR0017NotificationsFromTheAPI(repoRoot, report)
	validateADR0018CodeLeavesOnlyToTheProvider(repoRoot, report)

	if len(report.Violations) > 0 {
		return report, fmt.Errorf("found %d ADR compliance violation(s):\n- %s",
			len(report.Violations), strings.Join(report.Violations, "\n- "))
	}

	return report, nil
}

func validateADRCatalog(repoRoot string, report *ValidationReport) {
	adrDir := filepath.Join(repoRoot, "docs", "adr")
	readmePath := filepath.Join(adrDir, "README.md")

	readmeBytes, err := os.ReadFile(readmePath)
	if err != nil {
		report.Violations = append(report.Violations, fmt.Sprintf("ADR Catalog: missing docs/adr/README.md (%v)", err))
		return
	}
	readmeContent := string(readmeBytes)

	entries, err := os.ReadDir(adrDir)
	if err != nil {
		report.Violations = append(report.Violations, fmt.Sprintf("ADR Catalog: cannot read docs/adr directory (%v)", err))
		return
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") || entry.Name() == "README.md" {
			continue
		}
		name := entry.Name()
		report.CheckedADRs = append(report.CheckedADRs, name)

		if !strings.Contains(readmeContent, name) {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR Catalog: %s is not indexed in docs/adr/README.md", name))
		}

		contentBytes, err := os.ReadFile(filepath.Join(adrDir, name))
		if err != nil {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR Catalog: failed to read %s (%v)", name, err))
			continue
		}
		content := string(contentBytes)
		for _, section := range requiredADRSections {
			if !strings.Contains(content, section) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR Catalog: %s is missing required section %q", name, section))
			}
		}
	}
	sort.Strings(report.CheckedADRs)
}

func validateADR0001CleanArchitecture(repoRoot string, report *ValidationReport) {
	fset := token.NewFileSet()

	domainDir := filepath.Join(repoRoot, "backend", "internal", "domain")
	_ = filepath.WalkDir(domainDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		fileAst, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			report.Violations = append(report.Violations, fmt.Sprintf("ADR-0001: failed to parse %s: %v", path, parseErr))
			return nil
		}
		for _, imp := range fileAst.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if isForbiddenDomainImport(impPath) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0001: domain file %s imports forbidden package %q", relPath(repoRoot, path), impPath))
			}
		}
		return nil
	})

	usecaseDir := filepath.Join(repoRoot, "backend", "internal", "usecase")
	_ = filepath.WalkDir(usecaseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		fileAst, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			report.Violations = append(report.Violations, fmt.Sprintf("ADR-0001: failed to parse %s: %v", path, parseErr))
			return nil
		}
		for _, imp := range fileAst.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if isForbiddenUseCaseImport(impPath) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0001: usecase file %s imports forbidden outer package %q", relPath(repoRoot, path), impPath))
			}
		}
		return nil
	})
}

func isForbiddenDomainImport(impPath string) bool {
	if strings.Contains(impPath, "/internal/usecase") ||
		strings.Contains(impPath, "/internal/adapter") ||
		strings.Contains(impPath, "/internal/infrastructure") {
		return true
	}
	if impPath == "net/http" || impPath == "database/sql" {
		return true
	}
	// Allow internal/domain imports within the project module, forbid external third-party domains.
	if strings.Contains(impPath, "/internal/domain") {
		return false
	}
	firstSegment := strings.Split(impPath, "/")[0]
	return strings.Contains(firstSegment, ".")
}

func isForbiddenUseCaseImport(impPath string) bool {
	if strings.Contains(impPath, "/internal/adapter") ||
		strings.Contains(impPath, "/internal/infrastructure") {
		return true
	}
	if impPath == "net/http" || impPath == "database/sql" {
		return true
	}
	if strings.Contains(impPath, "/internal/domain") || strings.Contains(impPath, "/internal/usecase") {
		return false
	}
	firstSegment := strings.Split(impPath, "/")[0]
	return strings.Contains(firstSegment, ".")
}

func validateADR0002StrictTDD(repoRoot string, report *ValidationReport) {
	internalDir := filepath.Join(repoRoot, "backend", "internal")
	_ = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		base := filepath.Base(path)
		// Pure interface contracts (port) and generated sqlc code (sqlcgen) are exempt from direct package test files.
		if base == "port" || base == "sqlcgen" {
			return nil
		}
		entries, readErr := os.ReadDir(path)
		if readErr != nil {
			return nil
		}
		hasProdGo := false
		hasTestGo := false
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			if strings.HasSuffix(e.Name(), "_test.go") {
				hasTestGo = true
			} else {
				hasProdGo = true
			}
		}
		if hasProdGo && !hasTestGo {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0002: package %s has production .go files but no *_test.go unit tests", relPath(repoRoot, path)))
		}
		return nil
	})
}

func validateADR0003And0004GoModAndMigrations(repoRoot string, report *ValidationReport) {
	goModPath := filepath.Join(repoRoot, "backend", "go.mod")
	goModBytes, err := os.ReadFile(goModPath)
	if err != nil {
		report.Violations = append(report.Violations, fmt.Sprintf("ADR-0003/ADR-0004: missing backend/go.mod (%v)", err))
		return
	}
	goMod := string(goModBytes)

	// ADR-0003 checks
	forbiddenRouters := []string{
		"github.com/gin-gonic/gin",
		"github.com/labstack/echo",
		"github.com/gofiber/fiber",
	}
	for _, router := range forbiddenRouters {
		if strings.Contains(goMod, router) {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0003: backend/go.mod imports forbidden router framework %q (must use go-chi/chi/v5 + net/http)", router))
		}
	}
	if !strings.Contains(goMod, "github.com/go-chi/chi/v5") {
		report.Violations = append(report.Violations,
			"ADR-0003: backend/go.mod must require github.com/go-chi/chi/v5")
	}

	// ADR-0004 checks
	if strings.Contains(goMod, "gorm.io/gorm") {
		report.Violations = append(report.Violations,
			"ADR-0004: backend/go.mod imports forbidden ORM gorm.io/gorm (must use sqlc + pressly/goose/v3)")
	}
	if !strings.Contains(goMod, "github.com/pressly/goose/v3") {
		report.Violations = append(report.Violations,
			"ADR-0004: backend/go.mod must require github.com/pressly/goose/v3")
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "backend", "sqlc.yaml")); err != nil {
		report.Violations = append(report.Violations,
			"ADR-0004: missing backend/sqlc.yaml configuration")
	}

	migDir := filepath.Join(repoRoot, "backend", "internal", "infrastructure", "database", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		report.Violations = append(report.Violations,
			fmt.Sprintf("ADR-0004: missing migrations directory %s", relPath(repoRoot, migDir)))
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		migBytes, readErr := os.ReadFile(filepath.Join(migDir, entry.Name()))
		if readErr != nil {
			continue
		}
		migText := string(migBytes)
		if !strings.Contains(migText, "-- +goose Up") {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0004: migration %s is missing '-- +goose Up'", entry.Name()))
		}
		if strings.Contains(strings.ToLower(migText), "+goose down") {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0004: migration %s contains forbidden '+goose Down' (migrations must be strictly forward-only)", entry.Name()))
		}
	}
}

func validateADR0005ZeroClone(repoRoot string, report *ValidationReport) {
	fset := token.NewFileSet()
	internalDir := filepath.Join(repoRoot, "backend", "internal")
	_ = filepath.WalkDir(internalDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		fileAst, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return nil
		}
		for _, imp := range fileAst.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			if impPath == "os/exec" {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0005: %s imports forbidden package \"os/exec\" (zero local git clone rule)", relPath(repoRoot, path)))
			}
		}
		return nil
	})
}

func validateADR0007CooperativeCancellation(repoRoot string, report *ValidationReport) {
	fset := token.NewFileSet()
	usecaseDir := filepath.Join(repoRoot, "backend", "internal", "usecase")
	_ = filepath.WalkDir(usecaseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fileAst, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return nil
		}
		for _, decl := range fileAst.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() {
				continue
			}
			if !hasContextFirstParam(fn) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0007: exported usecase method %s in %s must accept context.Context as its first parameter",
						fn.Name.Name, relPath(repoRoot, path)))
			}
		}
		return nil
	})
}

func hasContextFirstParam(fn *ast.FuncDecl) bool {
	if fn.Type.Params == nil || len(fn.Type.Params.List) == 0 {
		return false
	}
	firstParam := fn.Type.Params.List[0]
	sel, ok := firstParam.Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	return ident.Name == "context" && sel.Sel.Name == "Context"
}

func validateADR0008And0009FrontendIfPresent(repoRoot string, report *ValidationReport) {
	frontendPkg := filepath.Join(repoRoot, "frontend", "package.json")
	if _, err := os.Stat(frontendPkg); err != nil {
		// Frontend not scaffolded yet.
		return
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "frontend", ".mcp.json")); err != nil {
		report.Violations = append(report.Violations,
			"ADR-0009: frontend/.mcp.json is required for Angular CLI MCP integration")
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "frontend", "public", "i18n", "pt-BR.json")); err != nil {
		report.Violations = append(report.Violations,
			"ADR-0008: frontend/public/i18n/pt-BR.json default locale file is missing")
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "frontend", "public", "i18n", "en-US.json")); err != nil {
		report.Violations = append(report.Violations,
			"ADR-0008: frontend/public/i18n/en-US.json secondary locale file is missing")
	}

	appDir := filepath.Join(repoRoot, "frontend", "src", "app")
	if _, err := os.Stat(appDir); err != nil {
		return
	}

	validateADR0008TemplateTranslationKeys(repoRoot, appDir, report)
	validateADR0008HardcodedText(repoRoot, appDir, report)

	// ADR-0001 Frontend Clean Architecture check
	feDomainDir := filepath.Join(appDir, "domain")
	_ = filepath.WalkDir(feDomainDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ts") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		text := string(raw)
		for _, forbidden := range []string{"/application/", "/infrastructure/", "/presentation/", "../application", "../infrastructure", "../presentation", "@angular/common/http"} {
			if strings.Contains(text, forbidden) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0001: frontend domain file %s imports forbidden outer module %q", relPath(repoRoot, path), forbidden))
			}
		}
		return nil
	})

	feAppDir := filepath.Join(appDir, "application")
	_ = filepath.WalkDir(feAppDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".ts") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		text := string(raw)
		for _, forbidden := range []string{"/infrastructure/", "/presentation/", "../infrastructure", "../presentation", "@angular/common/http"} {
			if strings.Contains(text, forbidden) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0001: frontend application file %s imports forbidden outer module %q", relPath(repoRoot, path), forbidden))
			}
		}
		return nil
	})

	// ADR-0009 Presentation Componentization check:
	// If presentation/ exists, it must be organized into common/, features/, and layout/,
	// and no single *.component.html template may exceed 220 lines (no monolithic shell templates).
	presentationDir := filepath.Join(appDir, "presentation")
	if _, err := os.Stat(presentationDir); err == nil {
		for _, sub := range []string{"common", "features", "layout"} {
			if _, statErr := os.Stat(filepath.Join(presentationDir, sub)); statErr != nil {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0009: frontend presentation layer is missing required modular directory frontend/src/app/presentation/%s", sub))
			}
		}
		_ = filepath.WalkDir(presentationDir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".component.html") {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil
			}
			lineCount := strings.Count(string(raw), "\n") + 1
			if lineCount > 220 {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0009: monolithic component template %s has %d lines (max 220; split into common/ and features/ components)",
						relPath(repoRoot, path), lineCount))
			}
			return nil
		})
	}

	// ADR-0002 Frontend TDD check: every directory in src/app with implementation .ts files (excluding pure gateways/config) must have a .spec.ts file
	_ = filepath.WalkDir(appDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		if filepath.Base(path) == "gateways" {
			return nil
		}
		entries, readErr := os.ReadDir(path)
		if readErr != nil {
			return nil
		}
		hasImpl := false
		hasSpec := false
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".ts") {
				continue
			}
			name := e.Name()
			if strings.HasSuffix(name, ".spec.ts") {
				hasSpec = true
			} else if name != "index.ts" && name != "app.config.ts" && name != "app.routes.ts" {
				hasImpl = true
			}
		}
		if hasImpl && !hasSpec {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0002: frontend directory %s has implementation .ts files but no *.spec.ts tests", relPath(repoRoot, path)))
		}
		return nil
	})
}

var (
	translatePipePattern  = regexp.MustCompile(`\|\s*t\b`)
	translationKeyLiteral = regexp.MustCompile(`'([A-Za-z][\w-]*(?:\.[\w-]+)+)'`)
)

// validateADR0008TemplateTranslationKeys reports literal keys passed to the `t` pipe in any
// template that are missing from pt-BR.json or en-US.json (an untranslated key renders raw).
func validateADR0008TemplateTranslationKeys(repoRoot, appDir string, report *ValidationReport) {
	dictionaries := map[string]map[string]any{}
	for _, locale := range []string{"pt-BR", "en-US"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "frontend", "public", "i18n", locale+".json"))
		if err != nil {
			return
		}
		dict := map[string]any{}
		if err := json.Unmarshal(raw, &dict); err != nil {
			report.Violations = append(report.Violations, fmt.Sprintf("ADR-0008: %s.json is not valid JSON: %v", locale, err))
			return
		}
		dictionaries[locale] = dict
	}

	_ = filepath.WalkDir(appDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for _, key := range templateTranslationKeys(string(raw)) {
			for _, locale := range []string{"pt-BR", "en-US"} {
				if _, ok := dictionaries[locale][key]; !ok {
					report.Violations = append(report.Violations,
						fmt.Sprintf("ADR-0008: translation key %q used in %s is missing from %s.json", key, relPath(repoRoot, path), locale))
				}
			}
		}
		return nil
	})
}

// templateTranslationKeys returns the quoted keys in the expression before each `| t`, back to
// the start of its interpolation ({{) or attribute value ("), so `(a ? 'x' : 'y') | t` yields both.
func templateTranslationKeys(template string) []string {
	seen := map[string]bool{}
	var keys []string
	for _, loc := range translatePipePattern.FindAllStringIndex(template, -1) {
		before := template[:loc[0]]
		start := max(strings.LastIndex(before, "{{"), strings.LastIndex(before, `"`))
		expr := before[start+1:]
		for _, m := range translationKeyLiteral.FindAllStringSubmatch(expr, -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				keys = append(keys, m[1])
			}
		}
	}
	return keys
}

var (
	createStatementPattern = regexp.MustCompile(`(?i)CREATE\s+(TABLE|(?:UNIQUE\s+)?INDEX)\s+(IF\s+NOT\s+EXISTS)?`)
	queryNamePattern       = regexp.MustCompile(`--\s*name:\s*(\w+)`)
)

// validateADR0011IdempotentIntegrations checks the mechanical parts of ADR-0011.
func validateADR0011IdempotentIntegrations(repoRoot string, report *ValidationReport) {
	internal := filepath.Join(repoRoot, "backend", "internal")

	// 1. Inserts are upserts, or explain why a duplicate cannot happen.
	if raw, err := os.ReadFile(filepath.Join(internal, "adapter", "persistence", "queries", "queries.sql")); err == nil {
		blocks := strings.Split(string(raw), "-- name:")
		for _, block := range blocks[1:] {
			block = "-- name:" + block
			upper := strings.ToUpper(block)
			if !strings.Contains(upper, "INSERT INTO") || strings.Contains(upper, "ON CONFLICT") || strings.Contains(block, "-- idempotent:") {
				continue
			}
			name := "?"
			if m := queryNamePattern.FindStringSubmatch(block); m != nil {
				name = m[1]
			}
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0011: query %s inserts without ON CONFLICT or an \"-- idempotent:\" note", name))
		}
	}

	// 2. Schema statements are re-runnable.
	migDir := filepath.Join(internal, "infrastructure", "database", "migrations")
	if entries, err := os.ReadDir(migDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(migDir, entry.Name()))
			if readErr != nil {
				continue
			}
			for _, m := range createStatementPattern.FindAllStringSubmatch(string(raw), -1) {
				if strings.TrimSpace(m[2]) == "" {
					kind := "CREATE TABLE"
					if !strings.EqualFold(m[1], "TABLE") {
						kind = "CREATE INDEX"
					}
					report.Violations = append(report.Violations,
						fmt.Sprintf("ADR-0011: %s: %s without IF NOT EXISTS", entry.Name(), kind))
				}
			}
		}
	}

	// 3. Non-idempotent HTTP calls are not retried blindly.
	fset := token.NewFileSet()
	_ = filepath.WalkDir(filepath.Join(internal, "adapter"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isSelector(unwrapIndex(call.Fun), "resilience", "Retry") {
				return true
			}
			for _, arg := range call.Args {
				lit, ok := arg.(*ast.FuncLit)
				if !ok {
					continue
				}
				ast.Inspect(lit, func(inner ast.Node) bool {
					for _, method := range []string{"MethodPost", "MethodPatch"} {
						if isSelector(inner, "http", method) {
							report.Violations = append(report.Violations,
								fmt.Sprintf("ADR-0011: %s retries an http.%s request with resilience.Retry; use resilience.RetryNonIdempotent", relPath(repoRoot, path), method))
						}
					}
					return true
				})
			}
			return true
		})
		return nil
	})

	// 4. Every webhook ingest method has a redelivery test.
	webhookDir := filepath.Join(internal, "usecase", "webhook")
	entries, err := os.ReadDir(webhookDir)
	if err != nil {
		return
	}
	var ingestMethods []string
	covered := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, filepath.Join(webhookDir, entry.Name()), nil, 0)
		if parseErr != nil {
			continue
		}
		isTest := strings.HasSuffix(entry.Name(), "_test.go")
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			if !isTest && fn.Recv != nil && fn.Name.IsExported() && strings.HasPrefix(fn.Name.Name, "Ingest") {
				ingestMethods = append(ingestMethods, fn.Name.Name)
			}
			if isTest && strings.HasPrefix(fn.Name.Name, "Test") && strings.Contains(fn.Name.Name, "Redeliver") && fn.Body != nil {
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if sel, ok := n.(*ast.SelectorExpr); ok {
						covered[sel.Sel.Name] = true
					}
					return true
				})
			}
		}
	}
	sort.Strings(ingestMethods)
	for _, method := range ingestMethods {
		if !covered[method] {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0011: webhook ingest method %s has no test named *Redeliver* proving a repeated delivery is a no-op", method))
		}
	}
}

func unwrapIndex(expr ast.Expr) ast.Expr {
	switch e := expr.(type) {
	case *ast.IndexExpr:
		return e.X
	case *ast.IndexListExpr:
		return e.X
	}
	return expr
}

func isSelector(node ast.Node, pkg, name string) bool {
	sel, ok := node.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	ident, ok := sel.X.(*ast.Ident)
	return ok && ident.Name == pkg
}

var (
	stringLiteralPattern = regexp.MustCompile("'(?:[^'\\\\]|\\\\.)*'|\"(?:[^\"\\\\]|\\\\.)*\"|`[^`]*`")
	accentedPattern      = regexp.MustCompile(`[À-ÿ]`)
	// Common pt-BR UI words without accents; accented text is caught by accentedPattern.
	ptWordPattern        = regexp.MustCompile(`(?i)\b(todos|todas|agora|hoje|ontem|sem|mesclar|mesclado|mesclados|mesclando|mesclagem|aprovar|aprovando|aprovado|aprovados|cancelado|cancelada|sincronizando|sincronizado|silenciado|arquivo|arquivos|risco|nenhum|nenhuma|enviando|lote|raiz|pacote|usos|recolher|expandir|rodando|falhando|verde|pendente|aberto|abertos|dono|donos|seu|seus|sua|suas)\b`)
	interpolationPattern = regexp.MustCompile(`(?s)\{\{.*?\}\}`)
	tagPattern           = regexp.MustCompile(`(?s)<[^>]*>`)
	controlFlowPattern   = regexp.MustCompile(`@(if|else if|else|for|switch|case|default|empty|defer|placeholder|loading|error)\b[^{]*\{`)
	entityPattern        = regexp.MustCompile(`&#?\w+;`)
	wordPattern          = regexp.MustCompile(`[A-Za-zÀ-ÿ]{3,}`)
	literalAttrPattern   = regexp.MustCompile(`(?:^|\s)(label|title|placeholder|aria-label)="([^"{]*)"`)
)

// validateADR0008HardcodedText reports display text written outside the i18n dictionaries:
// pt-BR literals in TypeScript, raw text in templates, and literal label/title/placeholder/
// aria-label attributes. Specs, test fixtures and the LocaleStore fallback dictionary are exempt.
func validateADR0008HardcodedText(repoRoot, appDir string, report *ValidationReport) {
	_ = filepath.WalkDir(appDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "testing" {
				return filepath.SkipDir
			}
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".spec.ts") || name == "locale.store.ts" {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		rel := relPath(repoRoot, path)
		switch {
		case strings.HasSuffix(name, ".ts"):
			for i, line := range strings.Split(string(raw), "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "import ") {
					continue
				}
				for _, lit := range stringLiteralPattern.FindAllString(line, -1) {
					text := lit[1 : len(lit)-1]
					if accentedPattern.MatchString(text) || ptWordPattern.MatchString(text) {
						report.Violations = append(report.Violations,
							fmt.Sprintf("ADR-0008: %s:%d hardcoded text %q: move it to the i18n dictionaries", rel, i+1, text))
					}
				}
			}
		case strings.HasSuffix(name, ".html"):
			text := string(raw)
			for _, m := range literalAttrPattern.FindAllStringSubmatch(text, -1) {
				if wordPattern.MatchString(m[2]) {
					report.Violations = append(report.Violations,
						fmt.Sprintf("ADR-0008: %s literal %s=%q: bind it to a translation key", rel, m[1], m[2]))
				}
			}
			body := interpolationPattern.ReplaceAllString(text, " ")
			body = tagPattern.ReplaceAllString(body, "\n")
			body = controlFlowPattern.ReplaceAllString(body, " ")
			body = entityPattern.ReplaceAllString(body, " ")
			for _, chunk := range strings.Split(body, "\n") {
				chunk = strings.TrimSpace(strings.Trim(strings.TrimSpace(chunk), "}{"))
				if wordPattern.MatchString(chunk) {
					report.Violations = append(report.Violations,
						fmt.Sprintf("ADR-0008: %s raw text %q: render it through the t pipe", rel, chunk))
				}
			}
		}
		return nil
	})
}

// forbiddenIdentityHeader is assembled so this package does not trip its own scan.
var forbiddenIdentityHeader = "X-User-" + "ID"

func validateADR0010GitHubOnlyIdentity(repoRoot string, report *ValidationReport) {
	scanRoots := []string{
		filepath.Join(repoRoot, "backend", "internal"),
		filepath.Join(repoRoot, "frontend", "src", "app"),
	}
	for _, scanRoot := range scanRoots {
		_ = filepath.WalkDir(scanRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if d.Name() == "adrcheck" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			isGo := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
			isTS := strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".spec.ts")
			if !isGo && !isTS {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr == nil && strings.Contains(string(raw), forbiddenIdentityHeader) {
				report.Violations = append(report.Violations,
					fmt.Sprintf("ADR-0010: %s references the %s header; identity must come from the session", relPath(repoRoot, path), forbiddenIdentityHeader))
			}
			return nil
		})
	}

	migDir := filepath.Join(repoRoot, "backend", "internal", "infrastructure", "database", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(migDir, entry.Name()))
		if readErr == nil && strings.Contains(strings.ToLower(string(raw)), "password") {
			report.Violations = append(report.Violations,
				fmt.Sprintf("ADR-0010: migration %s defines a password column; GitHub is the only identity provider", entry.Name()))
		}
	}
}

// replicaLocalNote marks in-memory shared state that is allowed to differ between API replicas.
const replicaLocalNote = "replica-local:"

// validateADR0012ReplicaSharedState reports every struct in backend/internal that guards memory with
// a sync.Mutex or sync.RWMutex (state shared across requests) without a "replica-local:" note in its
// doc comment saying why that state may live in one replica's memory. Everything else belongs in
// Postgres, where every replica sees it.
func validateADR0012ReplicaSharedState(repoRoot string, report *ValidationReport) {
	root := filepath.Join(repoRoot, "backend", "internal")
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == "adrcheck" || d.Name() == "sqlcgen" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ParseComments)
		if parseErr != nil {
			return nil
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.TYPE {
				continue
			}
			for _, spec := range gen.Specs {
				ts := spec.(*ast.TypeSpec)
				st, ok := ts.Type.(*ast.StructType)
				if !ok || !holdsLock(st) {
					continue
				}
				doc := ts.Doc
				if doc == nil && len(gen.Specs) == 1 {
					doc = gen.Doc
				}
				if doc == nil || !strings.Contains(doc.Text(), replicaLocalNote) {
					report.Violations = append(report.Violations, fmt.Sprintf(
						"ADR-0012: type %s in %s keeps state in memory behind a lock; move it to Postgres or say why it may differ per replica with a %q note",
						ts.Name.Name, relPath(repoRoot, path), replicaLocalNote))
				}
			}
		}
		return nil
	})
}

func holdsLock(st *ast.StructType) bool {
	for _, field := range st.Fields.List {
		typ := field.Type
		if star, ok := typ.(*ast.StarExpr); ok {
			typ = star.X
		}
		if isSelector(typ, "sync", "Mutex") || isSelector(typ, "sync", "RWMutex") {
			return true
		}
	}
	return false
}

func relPath(root, target string) string {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return target
	}
	return rel
}

// validateADR0013AcknowledgedGitHubFailures checks that every GitHub failure reaches the user with a
// name: the GitHub adapter wraps a domain error kind in each error it builds, every code the API
// sends is one the SPA knows and translates in both locales, and the SPA's HTTP gateways never
// throw an error without a code.
func validateADR0013AcknowledgedGitHubFailures(repoRoot string, report *ValidationReport) {
	validateADR0013GitHubAdapterErrors(repoRoot, report)
	validateADR0013ErrorCodes(repoRoot, report)
	validateADR0013FrontendGateways(repoRoot, report)
}

func validateADR0013GitHubAdapterErrors(repoRoot string, report *ValidationReport) {
	dir := filepath.Join(repoRoot, "backend", "internal", "adapter", "github")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		fset := token.NewFileSet()
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			continue
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			unclassified := isSelector(call.Fun, "errors", "New")
			if isSelector(call.Fun, "fmt", "Errorf") && len(call.Args) > 0 {
				format, isLit := call.Args[0].(*ast.BasicLit)
				unclassified = isLit && !strings.Contains(format.Value, "%w")
			}
			if unclassified {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"ADR-0013: %s:%d builds a GitHub error without a domain kind; wrap an entity.Err* with %%w",
					relPath(repoRoot, path), fset.Position(call.Pos()).Line))
			}
			return true
		})
	}
}

var (
	apiCodeAssignment = regexp.MustCompile(`code\s*=\s*[^"\n]*"([a-z_]+)"`)
	apiCodeLiteral    = regexp.MustCompile(`"code"\s*:\s*"([a-z_]+)"`)
	knownCodesList    = regexp.MustCompile(`(?s)KNOWN_CODES[^=]*=\s*\[(.*?)\]`)
	quotedCode        = regexp.MustCompile(`'([a-z_]+)'`)
)

func validateADR0013ErrorCodes(repoRoot string, report *ValidationReport) {
	modelsPath := filepath.Join(repoRoot, "frontend", "src", "app", "domain", "models", "action-error.models.ts")
	models, err := os.ReadFile(modelsPath)
	if err != nil {
		return
	}
	known := map[string]bool{}
	var knownOrder []string
	if m := knownCodesList.FindSubmatch(models); m != nil {
		for _, q := range quotedCode.FindAllSubmatch(m[1], -1) {
			known[string(q[1])] = true
			knownOrder = append(knownOrder, string(q[1]))
		}
	}

	sent := map[string]bool{}
	handlerDir := filepath.Join(repoRoot, "backend", "internal", "adapter", "http")
	_ = filepath.WalkDir(handlerDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		for _, re := range []*regexp.Regexp{apiCodeAssignment, apiCodeLiteral} {
			for _, m := range re.FindAllSubmatch(src, -1) {
				sent[string(m[1])] = true
			}
		}
		return nil
	})
	sentCodes := make([]string, 0, len(sent))
	for code := range sent {
		sentCodes = append(sentCodes, code)
	}
	sort.Strings(sentCodes)
	for _, code := range sentCodes {
		if !known[code] {
			report.Violations = append(report.Violations, fmt.Sprintf(
				"ADR-0013: the API sends code %q but the SPA does not know it; add it to KNOWN_CODES in %s",
				code, relPath(repoRoot, modelsPath)))
		}
	}

	for _, locale := range []string{"pt-BR.json", "en-US.json"} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "frontend", "public", "i18n", locale))
		if err != nil {
			continue
		}
		var dict map[string]any
		if json.Unmarshal(raw, &dict) != nil {
			continue
		}
		for _, code := range knownOrder {
			if _, ok := dict["actions.error."+code]; !ok {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"ADR-0013: code %q has no %q in %s", code, "actions.error."+code, locale))
			}
		}
	}
}

var plainErrorThrow = regexp.MustCompile(`throw\s+new\s+Error\s*\(`)

func validateADR0013FrontendGateways(repoRoot string, report *ValidationReport) {
	dir := filepath.Join(repoRoot, "frontend", "src", "app", "infrastructure", "http")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".spec.ts") {
			continue
		}
		path := filepath.Join(dir, name)
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		if plainErrorThrow.Match(src) {
			report.Violations = append(report.Violations, fmt.Sprintf(
				"ADR-0013: %s throws a plain Error; throw an ActionError with the server's code", relPath(repoRoot, path)))
		}
	}
}

var (
	landingAttrURL   = regexp.MustCompile(`(?i)\b(?:src|srcset|poster|data)\s*=\s*["']([^"']+)["']`)
	landingLinkTag   = regexp.MustCompile(`(?i)<link\b[^>]*>`)
	landingHref      = regexp.MustCompile(`(?i)\bhref\s*=\s*["']([^"']+)["']`)
	landingLinkRel   = regexp.MustCompile(`(?i)\brel\s*=\s*["'](canonical|alternate|me|author|license)["']`)
	landingCSSURL    = regexp.MustCompile(`(?i)url\(\s*["']?([^"')\s]+)`)
	landingCSSImport = regexp.MustCompile(`(?i)@import\s+["']([^"']+)["']`)
	landingScriptTag = regexp.MustCompile(`(?i)<script\b`)
)

// landingBuildFiles are files that would turn the landing page into something built or scripted.
var landingBuildFiles = map[string]bool{
	"package.json": true, "package-lock.json": true, "pnpm-lock.yaml": true, "yarn.lock": true,
	"node_modules": true,
}

// validateADR0014StaticLandingPage checks that landing/, when present, is a static page GitHub Pages
// serves as is: an index.html, no build or package manifest, no JavaScript, and nothing fetched from
// another origin (fonts and images live in the directory). Plain <a href> links are not requests.
func validateADR0014StaticLandingPage(repoRoot string, report *ValidationReport) {
	landingDir := filepath.Join(repoRoot, "landing")
	if info, err := os.Stat(landingDir); err != nil || !info.IsDir() {
		return
	}
	if _, err := os.Stat(filepath.Join(landingDir, "index.html")); err != nil {
		report.Violations = append(report.Violations, "ADR-0014: landing/index.html is missing; GitHub Pages serves it as the site root")
	}

	_ = filepath.WalkDir(landingDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel := relPath(repoRoot, path)
		name := d.Name()
		ext := strings.ToLower(filepath.Ext(name))
		if landingBuildFiles[name] || ext == ".js" || ext == ".mjs" || ext == ".ts" {
			report.Violations = append(report.Violations, fmt.Sprintf(
				"ADR-0014: %s is a build or script file; the landing page ships only HTML, CSS, fonts and images", rel))
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || (ext != ".html" && ext != ".css") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		text := string(content)

		var refs []string
		for _, m := range landingCSSURL.FindAllStringSubmatch(text, -1) {
			refs = append(refs, m[1])
		}
		for _, m := range landingCSSImport.FindAllStringSubmatch(text, -1) {
			refs = append(refs, m[1])
		}
		if ext == ".html" {
			if landingScriptTag.MatchString(text) {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"ADR-0014: %s has a <script>; the landing page's motion is CSS only", rel))
			}
			for _, m := range landingAttrURL.FindAllStringSubmatch(text, -1) {
				refs = append(refs, strings.Fields(m[1])...)
			}
			for _, tag := range landingLinkTag.FindAllString(text, -1) {
				if landingLinkRel.MatchString(tag) {
					continue // metadata the browser does not fetch, like the canonical address
				}
				if m := landingHref.FindStringSubmatch(tag); m != nil {
					refs = append(refs, m[1])
				}
			}
		}
		for _, ref := range refs {
			lower := strings.ToLower(ref)
			if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "//") {
				report.Violations = append(report.Violations, fmt.Sprintf(
					"ADR-0014: %s loads %s; serve it from landing/ so no visitor request leaves the site", rel, ref))
			}
		}
		return nil
	})
}
