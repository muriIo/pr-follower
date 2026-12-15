package config_test

import (
	"strings"
	"testing"

	"github.com/murilo/pr-follower/backend/internal/infrastructure/config"
)

func envOf(vars map[string]string) func(string) string {
	return func(key string) string { return vars[key] }
}

func codes(s config.BriefSettings) []string {
	out := make([]string, 0, len(s.Problems))
	for _, p := range s.Problems {
		out = append(out, p.Code)
	}
	return out
}

func TestCheckBriefSettings_ReportsEveryProblemAtOnce(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		env   map[string]string
		codes []string
		state string
	}{
		{"unset is off, no problem", map[string]string{}, []string{}, "off"},
		{"valid anthropic", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "sk-ant-x1234"}, []string{}, "unchecked"},
		{"provider is case-insensitive", map[string]string{"BRIEF_PROVIDER": " Anthropic ", "BRIEF_API_KEY": "sk-ant-x"}, []string{}, "unchecked"},
		{"unknown provider", map[string]string{"BRIEF_PROVIDER": "antropic", "BRIEF_API_KEY": "k"}, []string{"provider_unknown"}, "misconfigured"},
		{"valid gemini, with its default model", map[string]string{"BRIEF_PROVIDER": "gemini", "BRIEF_API_KEY": "AIzaSyX"}, []string{}, "unchecked"},
		{"gemini through a gateway", map[string]string{"BRIEF_PROVIDER": "gemini", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "https://gw.example.com"}, []string{}, "unchecked"},
		{"gemini always needs a key", map[string]string{"BRIEF_PROVIDER": "gemini", "BRIEF_BASE_URL": "http://gateway:4000"}, []string{"key_missing"}, "misconfigured"},
		{"provider without key", map[string]string{"BRIEF_PROVIDER": "anthropic"}, []string{"key_missing"}, "misconfigured"},
		{"key without provider", map[string]string{"BRIEF_API_KEY": "sk-ant-x"}, []string{"key_without_provider"}, "off"},
		{"model and base url without provider", map[string]string{"BRIEF_MODEL": "m", "BRIEF_BASE_URL": "https://gw"}, []string{"model_without_provider", "base_url_without_provider"}, "off"},
		{"unparseable base url", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "::not a url"}, []string{"base_url_invalid"}, "misconfigured"},
		{"plain http to a public host", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "http://gateway.example.com"}, []string{"base_url_insecure"}, "misconfigured"},
		{"plain http to localhost", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "http://localhost:4000"}, []string{}, "unchecked"},
		{"plain http to a private address", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "http://10.0.3.7:8000/v1"}, []string{}, "unchecked"},
		{"bad numbers", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_DAILY_LIMIT_PER_USER": "lots", "BRIEF_MAX_INPUT_BYTES": "5"}, []string{"daily_limit_invalid", "max_input_invalid"}, "misconfigured"},
		{"another provider's key is only a warning", map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "AIzaSyX"}, []string{"key_other_provider"}, "unchecked"},
		{"valid openai-compatible gateway", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_API_KEY": "sk-proj-x", "BRIEF_MODEL": "gpt-5.1", "BRIEF_BASE_URL": "https://api.openai.com/v1"}, []string{}, "unchecked"},
		{"openai needs a base url and a model", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_API_KEY": "sk-x"}, []string{"model_missing", "base_url_missing"}, "misconfigured"},
		{"self-hosted openai-compatible server needs no key", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_MODEL": "llama3.3", "BRIEF_BASE_URL": "http://localhost:11434/v1"}, []string{}, "unchecked"},
		{"a public openai-compatible server needs a key", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_MODEL": "m", "BRIEF_BASE_URL": "https://llm.example.com/v1"}, []string{"key_missing"}, "misconfigured"},
		{"an anthropic key on openai is only a warning", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_API_KEY": "sk-ant-x", "BRIEF_MODEL": "m", "BRIEF_BASE_URL": "https://gw.example.com/v1"}, []string{"key_other_provider"}, "unchecked"},
		{"valid opencode", map[string]string{"BRIEF_PROVIDER": "opencode", "BRIEF_API_KEY": "oc_sk_x", "BRIEF_MODEL": "kimi-k3"}, []string{}, "unchecked"},
		{"an older opencode key looks like openai's", map[string]string{"BRIEF_PROVIDER": "opencode", "BRIEF_API_KEY": "sk-x", "BRIEF_MODEL": "kimi-k3"}, []string{}, "unchecked"},
		{"opencode needs a model and a key", map[string]string{"BRIEF_PROVIDER": "opencode"}, []string{"model_missing", "key_missing"}, "misconfigured"},
		{"opencode has one address", map[string]string{"BRIEF_PROVIDER": "opencode", "BRIEF_API_KEY": "oc_sk_x", "BRIEF_MODEL": "kimi-k3", "BRIEF_BASE_URL": "https://gw.example.com/v1"}, []string{"base_url_not_used"}, "misconfigured"},
		{"an anthropic key on opencode is only a warning", map[string]string{"BRIEF_PROVIDER": "opencode", "BRIEF_API_KEY": "sk-ant-x", "BRIEF_MODEL": "kimi-k3"}, []string{"key_other_provider"}, "unchecked"},
		{"an opencode key on openai is only a warning", map[string]string{"BRIEF_PROVIDER": "openai", "BRIEF_API_KEY": "oc_sk_x", "BRIEF_MODEL": "m", "BRIEF_BASE_URL": "https://gw.example.com/v1"}, []string{"key_other_provider"}, "unchecked"},
		{"everything wrong", map[string]string{"BRIEF_PROVIDER": "claude", "BRIEF_BASE_URL": "http://api.example.com", "BRIEF_MAX_INPUT_BYTES": "x"}, []string{"provider_unknown", "key_missing", "base_url_insecure", "max_input_invalid"}, "misconfigured"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := config.CheckBriefSettings(envOf(c.env))
			if got := strings.Join(codes(s), ","); got != strings.Join(c.codes, ",") {
				t.Fatalf("problems = %q, want %q", got, strings.Join(c.codes, ","))
			}
			if string(s.State()) != c.state {
				t.Fatalf("state = %q, want %q", s.State(), c.state)
			}
			for _, p := range s.Problems {
				if p.Variable == "" || p.Message == "" {
					t.Fatalf("every problem names its variable and its fix: %+v", p)
				}
			}
		})
	}
}

// A self-hosted server is reached by its Compose or Kubernetes service name, or a private DNS zone:
// plain http is fine there and it often takes no key. Anything that could be public is neither.
func TestCheckBriefSettings_InternalHostNames(t *testing.T) {
	t.Parallel()
	check := func(host string) string {
		return strings.Join(codes(config.CheckBriefSettings(envOf(map[string]string{
			"BRIEF_PROVIDER": "openai", "BRIEF_MODEL": "m", "BRIEF_BASE_URL": "http://" + host + ":11434/v1",
		}))), ",")
	}
	for _, host := range []string{"ollama", "Ollama", "vllm-gpu", "ollama.ai.svc.cluster.local", "ollama.ai.svc.cluster.local.", "llm.acme.internal", "host.docker.internal", "[::1]", "10.0.3.7"} {
		if got := check(host); got != "" {
			t.Errorf("%s is internal: problems = %q", host, got)
		}
	}
	for _, host := range []string{"llm.example.com", "internal.example.com", "llm.notinternal", "svc.cluster.local.example.com", "cluster.local", "8.8.8.8", "134744072", "0x08080808", "[2001:4860:4860::8888]"} {
		if got := check(host); got != "key_missing,base_url_insecure" {
			t.Errorf("%s may be public: problems = %q", host, got)
		}
	}
}

func TestCheckBriefSettings_SuggestsTheClosestProvider(t *testing.T) {
	t.Parallel()
	s := config.CheckBriefSettings(envOf(map[string]string{"BRIEF_PROVIDER": "antropic", "BRIEF_API_KEY": "k"}))
	msg := s.Problems[0].Message
	if !strings.Contains(msg, `did you mean "anthropic"`) || !strings.Contains(msg, "openai") {
		t.Fatalf("the message suggests the closest name and lists the valid ones, got %q", msg)
	}
}

func TestCheckBriefSettings_DefaultsAndKeyHint(t *testing.T) {
	t.Parallel()
	s := config.CheckBriefSettings(envOf(map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "sk-ant-secretXYZ4"}))
	if s.Model != "claude-sonnet-5-5" || s.DailyLimitPerUser != 30 || s.MaxInputBytes != 200_000 {
		t.Fatalf("defaults: %+v", s)
	}
	if s.KeyHint() != "…XYZ4" || s.BaseURLHost() != "" {
		t.Fatalf("hint %q host %q", s.KeyHint(), s.BaseURLHost())
	}
	for _, p := range s.Problems {
		if strings.Contains(p.Message, "secretXYZ4") {
			t.Fatal("a message never shows the key")
		}
	}
	gw := config.CheckBriefSettings(envOf(map[string]string{"BRIEF_PROVIDER": "anthropic", "BRIEF_API_KEY": "k", "BRIEF_BASE_URL": "https://llm.acme.internal/anthropic/v1"}))
	if gw.BaseURLHost() != "llm.acme.internal" {
		t.Fatalf("a gateway shows its host only, got %q", gw.BaseURLHost())
	}
}

func TestLoadFromEnv_ABrokenBriefSettingNeverStopsTheServer(t *testing.T) {
	t.Setenv("BRIEF_PROVIDER", "nonsense")
	cfg, err := config.LoadFromEnv()
	if err != nil {
		t.Fatalf("briefs are optional: a wrong setting turns them off, got %v", err)
	}
	if cfg.Brief.State() != "misconfigured" {
		t.Fatalf("state = %q", cfg.Brief.State())
	}
}
