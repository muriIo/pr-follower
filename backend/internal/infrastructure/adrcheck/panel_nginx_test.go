package adrcheck_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The panel compresses its own static files only. A compressed API response that mixes a secret with
// text an attacker chose leaks the secret through its length (BREACH), and compressing the event
// stream holds events back.
func TestPanelNginx_CompressesStaticFilesAndNeverTheAPI(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "frontend", "nginx.conf.template"))
	if err != nil {
		t.Fatal(err)
	}
	conf := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(string(raw), "")

	locations := regexp.MustCompile(`(?s)location ([^{]+)\{(.*?)\n    \}`).FindAllStringSubmatch(conf, -1)
	proxied, static := 0, 0
	for _, loc := range locations {
		name, body := strings.TrimSpace(loc[1]), loc[2]
		on := strings.Contains(body, "gzip on;")
		switch {
		case strings.Contains(body, "proxy_pass"):
			proxied++
			if on || !strings.Contains(body, "gzip off;") {
				t.Errorf("location %s proxies the API: it must say gzip off", name)
			}
		case name == "/":
			static++
			if !on {
				t.Errorf("location %s serves the panel's files: it must say gzip on", name)
			}
		}
	}
	if proxied != 2 || static != 1 {
		t.Fatalf("found %d proxied and %d static locations, want 2 and 1", proxied, static)
	}
}
