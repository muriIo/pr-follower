package service

import (
	"path"
	"slices"
	"strings"
)

// TouchesReadiness reports whether any changed path could change a file-based checklist item: the
// exact files of the catalog, workflows, PR templates, and (by basename, at any depth) the package
// manifests and linter configs the dependabot and linter items judge by. A push that touches none
// of them cannot move the checklist, so it is not worth a check. It reuses the matchers of
// EvaluateReadiness, so what is detected and what re-queues a check never drift apart.
func TouchesReadiness(paths []string) bool {
	for _, p := range paths {
		p = strings.TrimPrefix(p, "/")
		base := path.Base(p)
		switch {
		case slices.Contains(codeownersFiles, p), slices.Contains(agentFiles, p), slices.Contains(dependabotFiles, p),
			isWorkflowFile(p), isPRTemplate(p),
			slices.Contains(dependabotManifests, base), strings.HasSuffix(base, ".csproj"):
			return true
		}
		for _, s := range lintStacks {
			if s.manifests(base) || s.configs(base) {
				return true
			}
		}
	}
	return false
}
