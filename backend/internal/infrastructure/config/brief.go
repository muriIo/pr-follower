package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// BriefSettings are the "Brief me" settings (docs/implementation-plan.md §8), read together so every
// problem is reported at once. A wrong setting never stops the server: briefs are optional, so it
// turns them off and says why (ADR-0018).
type BriefSettings struct {
	Provider string
	// APIKey is a secret: never log it (KeyHint shows its last four characters).
	APIKey            string
	Model             string
	BaseURL           string
	DailyLimitPerUser int
	MaxInputBytes     int
	Problems          []BriefConfigProblem
}

// BriefConfigProblem is one wrong setting: a stable code (phrased by the panel), the variable, and
// an English message with its fix for logs and `server -check-config`. A warning does not turn
// briefs off.
type BriefConfigProblem struct {
	Code     string
	Variable string
	Message  string
	Warning  bool
}

// briefProviders are the provider names the configuration knows, with their default model. Built
// says whether this version ships its adapter. Provider hosts live only in the adapters (ADR-0018).
var briefProviders = []struct {
	name, model string
	built       bool
	// needsBaseURL: the provider has no single API host (an OpenAI-compatible server is anywhere).
	needsBaseURL bool
	// oneAddress: the provider is a single service, so a base URL is a mistake, not a gateway.
	oneAddress bool
}{
	{name: "anthropic", model: "claude-sonnet-5-5", built: true},
	{name: "openai", built: true, needsBaseURL: true},
	{name: "opencode", built: true, oneAddress: true},
	{name: "gemini"},
}

const (
	defaultBriefDailyLimit    = 30
	maxBriefDailyLimit        = 10_000
	defaultBriefMaxInputBytes = 200_000
	minBriefMaxInputBytes     = 10_000
	maxBriefMaxInputBytes     = 4_000_000
)

// CheckBriefSettings reads every BRIEF_* variable through getenv and reports every problem.
func CheckBriefSettings(getenv func(string) string) BriefSettings {
	get := func(key string) string { return strings.TrimSpace(getenv(key)) }
	s := BriefSettings{
		Provider: strings.ToLower(get("BRIEF_PROVIDER")),
		APIKey:   get("BRIEF_API_KEY"),
		Model:    get("BRIEF_MODEL"),
		BaseURL:  strings.TrimRight(get("BRIEF_BASE_URL"), "/"),
	}
	add := func(code, variable, format string, args ...any) {
		s.Problems = append(s.Problems, BriefConfigProblem{Code: code, Variable: variable, Message: fmt.Sprintf(format, args...)})
	}

	if s.Provider == "" {
		if s.APIKey != "" {
			add("key_without_provider", "BRIEF_API_KEY", "BRIEF_API_KEY is set but BRIEF_PROVIDER is not, so briefs are off: set BRIEF_PROVIDER (%s) or remove the key", validProviders())
		}
		if s.Model != "" {
			add("model_without_provider", "BRIEF_MODEL", "BRIEF_MODEL is set but BRIEF_PROVIDER is not, so briefs are off: set BRIEF_PROVIDER or remove BRIEF_MODEL")
		}
		if s.BaseURL != "" {
			add("base_url_without_provider", "BRIEF_BASE_URL", "BRIEF_BASE_URL is set but BRIEF_PROVIDER is not, so briefs are off: set BRIEF_PROVIDER or remove BRIEF_BASE_URL")
		}
		return s
	}

	known, oneAddress := false, false
	for _, p := range briefProviders {
		if p.name != s.Provider {
			continue
		}
		known, oneAddress = true, p.oneAddress
		if !p.built {
			add("provider_not_available", "BRIEF_PROVIDER", "BRIEF_PROVIDER %q is planned but not in this version: use anthropic, openai or opencode, or upgrade to a version that ships it", s.Provider)
		}
		if s.Model == "" {
			s.Model = p.model
		}
		if p.built && s.Model == "" {
			add("model_missing", "BRIEF_MODEL", "BRIEF_PROVIDER is %q but BRIEF_MODEL is empty: name a model the provider serves (an id from its model list)", s.Provider)
		}
		if p.needsBaseURL && s.BaseURL == "" {
			add("base_url_missing", "BRIEF_BASE_URL", "BRIEF_PROVIDER is %q but BRIEF_BASE_URL is empty: set the API root the server documents, /v1 included, like http://localhost:11434/v1", s.Provider)
		}
	}
	if !known {
		suggestion := ""
		if closest := closestProvider(s.Provider); closest != "" {
			suggestion = fmt.Sprintf(`did you mean "%s"? `, closest)
		}
		add("provider_unknown", "BRIEF_PROVIDER", "BRIEF_PROVIDER %q is not a provider: %svalid values are %s", s.Provider, suggestion, validProviders())
	}
	if s.APIKey == "" && !(s.Provider == "openai" && selfHosted(s.BaseURL)) {
		add("key_missing", "BRIEF_API_KEY", "BRIEF_PROVIDER is %q but BRIEF_API_KEY is empty: set the provider's API key", s.Provider)
	}
	switch {
	case s.BaseURL != "" && oneAddress:
		add("base_url_not_used", "BRIEF_BASE_URL", "BRIEF_PROVIDER %q has one address, so BRIEF_BASE_URL has no use: remove it, or set BRIEF_PROVIDER=openai to go through an OpenAI-compatible gateway", s.Provider)
	case s.BaseURL != "":
		checkBriefBaseURL(s.BaseURL, add)
	}
	s.DailyLimitPerUser = briefNumber(get("BRIEF_DAILY_LIMIT_PER_USER"), defaultBriefDailyLimit, 1, maxBriefDailyLimit,
		"daily_limit_invalid", "BRIEF_DAILY_LIMIT_PER_USER", add)
	s.MaxInputBytes = briefNumber(get("BRIEF_MAX_INPUT_BYTES"), defaultBriefMaxInputBytes, minBriefMaxInputBytes, maxBriefMaxInputBytes,
		"max_input_invalid", "BRIEF_MAX_INPUT_BYTES", add)

	if known && s.APIKey != "" {
		if other := keyOwner(s.APIKey); other != "" && other != s.Provider && !(other == "openai" && s.Provider == "opencode") { // OpenCode issues sk- keys too
			s.Problems = append(s.Problems, BriefConfigProblem{
				Code: "key_other_provider", Variable: "BRIEF_API_KEY", Warning: true,
				Message: fmt.Sprintf("BRIEF_API_KEY looks like a %s key but BRIEF_PROVIDER is %q: fine through a gateway, otherwise check the key", other, s.Provider),
			})
		}
	}
	return s
}

// selfHosted: a server on localhost, a private address or an internal host name, which often takes no key (Ollama, vLLM).
func selfHosted(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && raw != "" && isLocalHost(u.Hostname())
}

func checkBriefBaseURL(raw string, add func(code, variable, format string, args ...any)) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		add("base_url_invalid", "BRIEF_BASE_URL", "BRIEF_BASE_URL %q is not an http(s) URL: write it like https://gateway.example.com/v1", raw)
		return
	}
	if u.Scheme == "http" && !isLocalHost(u.Hostname()) {
		add("base_url_insecure", "BRIEF_BASE_URL", "BRIEF_BASE_URL uses plain http to %s: use https, or http only to localhost, a private address or an internal host name (a single label like ollama, *.svc.cluster.local, *.internal)", u.Hostname())
	}
}

// isLocalHost: localhost, a private address, or a name public DNS does not serve: a single label
// (a Compose or Kubernetes service), *.svc.cluster.local, or *.internal (reserved for private use).
// The name is judged as written, not resolved, so the check stays pure.
func isLocalHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return false
	}
	if !strings.Contains(host, ".") {
		// Some resolvers read 134744072 and 0x08080808 as public addresses, so a label starts with a letter.
		return host[0] >= 'a' && host[0] <= 'z'
	}
	return strings.HasSuffix(host, ".svc.cluster.local") || strings.HasSuffix(host, ".internal")
}

func briefNumber(raw string, fallback, lo, hi int, code, variable string, add func(code, variable, format string, args ...any)) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		add(code, variable, "%s %q must be a whole number from %d to %d (default %d)", variable, raw, lo, hi, fallback)
		return fallback
	}
	return n
}

// keyOwner guesses which provider issued a key from its prefix ("" when it cannot tell).
func keyOwner(key string) string {
	switch {
	case strings.HasPrefix(key, "sk-ant-"):
		return "anthropic"
	case strings.HasPrefix(key, "AIza"):
		return "gemini"
	case strings.HasPrefix(key, "oc_"):
		return "opencode"
	case strings.HasPrefix(key, "sk-"):
		return "openai"
	}
	return ""
}

func validProviders() string {
	names := make([]string, 0, len(briefProviders))
	for _, p := range briefProviders {
		names = append(names, p.name)
	}
	return strings.Join(names, ", ")
}

// closestProvider is the known provider within two edits of name, "" when none is.
func closestProvider(name string) string {
	best, bestDist := "", 3
	for _, p := range briefProviders {
		if d := editDistance(name, p.name); d < bestDist {
			best, bestDist = p.name, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// HasErrors reports a problem that is not a warning.
func (s BriefSettings) HasErrors() bool {
	for _, p := range s.Problems {
		if !p.Warning {
			return true
		}
	}
	return false
}

// State is what the static check alone tells: off, misconfigured, or unchecked (to be probed).
func (s BriefSettings) State() entity.BriefState {
	switch {
	case s.Provider == "":
		return entity.BriefStateOff
	case s.HasErrors():
		return entity.BriefStateMisconfigured
	}
	return entity.BriefStateUnchecked
}

// ProblemCodes are the problems' codes, warnings included.
func (s BriefSettings) ProblemCodes() []string {
	out := make([]string, 0, len(s.Problems))
	for _, p := range s.Problems {
		out = append(out, p.Code)
	}
	return out
}

// KeyHint is the key's last four characters ("" without a key).
func (s BriefSettings) KeyHint() string {
	if len(s.APIKey) < 4 {
		return ""
	}
	return "…" + s.APIKey[len(s.APIKey)-4:]
}

// BaseURLHost is the host of BRIEF_BASE_URL ("" without one: briefs go to the provider's own API
// host, which only its adapter knows).
func (s BriefSettings) BaseURLHost() string {
	if u, err := url.Parse(s.BaseURL); err == nil && s.BaseURL != "" {
		return u.Hostname()
	}
	return ""
}
