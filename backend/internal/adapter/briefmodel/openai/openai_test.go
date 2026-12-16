package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel/openai"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// Bodies replay the shapes the Chat Completions and Models APIs answer with (OpenAI API reference,
// 2026-12; vLLM, Ollama and LiteLLM answer the same shapes).
const (
	modelsBody     = `{"object":"list","data":[{"id":"gpt-5.1","object":"model","created":1,"owned_by":"openai"},{"id":"team-model","object":"model","created":1,"owned_by":"acme"}]}`
	completionBody = `{"id":"chatcmpl-1","object":"chat.completion","created":1,"model":"team-model",
		"choices":[{"index":0,"message":{"role":"assistant","content":"{\"summary\":[\"ok\"]}","refusal":null},"finish_reason":"stop"}],
		"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`
	refusalBody = `{"id":"chatcmpl-2","object":"chat.completion","created":1,"model":"team-model",
		"choices":[{"index":0,"message":{"role":"assistant","content":null,"refusal":"I can't help with that."},"finish_reason":"stop"}]}`
	filteredBody = `{"id":"chatcmpl-3","object":"chat.completion","created":1,"model":"team-model",
		"choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"content_filter"}]}`
	authError      = `{"error":{"message":"Incorrect API key provided: sk-...test.","type":"invalid_request_error","param":null,"code":"invalid_api_key"}}`
	notFoundError  = `{"error":{"message":"The model 'nope' does not exist","type":"invalid_request_error","param":null,"code":"model_not_found"}}`
	noCredits      = `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","param":null,"code":"credit_balance_exhausted"}}`
	oldNoCredits   = `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`
	spendLimit     = `{"error":{"message":"Project spend limit reached","type":"rate_limit_error","param":null,"code":"project_spend_limit_exceeded"}}`
	usageLimit     = `{"error":{"message":"Organization usage limit reached","type":"rate_limit_error","param":null,"code":"organization_usage_limit_exceeded"}}`
	rateError      = `{"error":{"message":"Rate limit reached","type":"requests","param":null,"code":"rate_limit_exceeded"}}`
	invalidRequest = `{"error":{"message":"This model's maximum context length is 8192 tokens","type":"invalid_request_error","param":"messages","code":"context_length_exceeded"}}`
)

func fastBackoff() resilience.BackoffConfig {
	return resilience.BackoffConfig{BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 3,
		SleepFunc: func(context.Context, time.Duration) error { return nil }}
}

func newModel(server *httptest.Server, model string) *openai.Model {
	return openai.New(openai.Config{
		APIKey: "sk-test", Model: model, BaseURL: server.URL + "/v1/", HTTPClient: server.Client(), Backoff: fastBackoff(),
	})
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func TestProbe_EachOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		model  string
		status int
		body   string
		want   error
	}{
		{"ready", "team-model", 200, modelsBody, nil},
		{"key refused", "team-model", 401, authError, entity.ErrBriefKeyRefused},
		{"key without access", "team-model", 403, `{"error":{"message":"forbidden"}}`, entity.ErrBriefKeyRefused},
		{"model not served", "nope", 200, modelsBody, entity.ErrBriefModelNotFound},
		{"no models route", "team-model", 404, `{"error":{"message":"not found"}}`, entity.ErrBriefProviderUnavailable},
		{"down", "team-model", 502, `bad gateway`, entity.ErrBriefProviderUnavailable},
		{"not an api", "team-model", 200, `<html>login</html>`, entity.ErrBriefProviderUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer sk-test" {
					t.Errorf("probe: %s %s", r.Method, r.URL.Path)
				}
				reply(w, c.status, c.body)
			}))
			defer server.Close()
			err := newModel(server, c.model).Probe(context.Background())
			if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("Probe() = %v, want %v", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), "sk-test") {
				t.Fatal("an error never shows the key")
			}
		})
	}
}

func TestProbe_Unreachable(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if err := newModel(server, "team-model").Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_SendsThePromptAndReturnsTheText(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("brief: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		msgs, _ := body["messages"].([]any)
		if body["model"] != "team-model" || body["max_completion_tokens"] != float64(4000) || len(msgs) != 2 || body["tools"] != nil || body["stream"] == true {
			t.Errorf("request body: %v", body)
		}
		if m := msgs[0].(map[string]any); m["role"] != "system" || m["content"] != "sys" {
			t.Errorf("system message: %v", m)
		}
		if m := msgs[1].(map[string]any); m["role"] != "user" || m["content"] != "data" {
			t.Errorf("user message: %v", m)
		}
		reply(w, 200, completionBody)
	}))
	defer server.Close()
	got, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "sys", User: "data", MaxOutputTokens: 4000})
	if err != nil || got.Text != `{"summary":["ok"]}` {
		t.Fatalf("Brief() = %+v, %v", got, err)
	}
}

func TestBrief_RefusalsAreProviderUnavailable(t *testing.T) {
	t.Parallel()
	for _, body := range []string{refusalBody, filteredBody} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reply(w, 200, body) }))
		_, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
		server.Close()
		if !errors.Is(err, entity.ErrBriefProviderUnavailable) {
			t.Fatalf("a declined brief: %v", err)
		}
	}
}

// Reasoning counts against the limit, so a model may stop before it writes or halfway through.
func TestBrief_AnAnswerCutOrEmptyIsNotABrief(t *testing.T) {
	t.Parallel()
	for name, choice := range map[string]string{
		"nothing written": `{"message":{"content":""},"finish_reason":"length"}`,
		"cut halfway":     `{"message":{"content":"{\"summary\":[\"o"},"finish_reason":"length"}`,
		"blank":           `{"message":{"content":" \n"},"finish_reason":"stop"}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reply(w, 200, `{"choices":[`+choice+`]}`) }))
		got, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
		server.Close()
		if !errors.Is(err, entity.ErrBriefProviderUnavailable) {
			t.Errorf("%s: Brief() = %+v, %v", name, got, err)
		}
	}
}

func TestBrief_RetriesOnlyWhatTheProviderSaysToRetry(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			reply(w, 429, rateError)
			return
		}
		reply(w, 200, completionBody)
	}))
	defer server.Close()
	if _, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10}); err != nil {
		t.Fatalf("a rate limit with Retry-After is retried: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestBrief_RateLimitedPastRetriesSaysWhen(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		reply(w, 429, rateError)
	}))
	defer server.Close()
	_, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || time.Until(retry.RetryAt) < time.Minute {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_MapsFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		body   string
		want   error
		calls  int32
	}{
		{401, authError, entity.ErrBriefKeyRefused, 1},
		{404, notFoundError, entity.ErrBriefModelNotFound, 1},
		{400, invalidRequest, entity.ErrBriefProviderUnavailable, 1},
		{429, noCredits, entity.ErrBriefNoCredits, 1},
		{429, oldNoCredits, entity.ErrBriefNoCredits, 1},
		{429, spendLimit, entity.ErrBriefNoCredits, 1},
		{429, usageLimit, entity.ErrBriefNoCredits, 1},
		{402, `{"error":{"message":"Payment Required"}}`, entity.ErrBriefNoCredits, 1},
		{429, rateError, entity.ErrBriefProviderUnavailable, 1},
		{500, `{"error":{"message":"boom"}}`, entity.ErrBriefProviderUnavailable, 1}, // a POST is not repeated on 5xx
	}
	for _, c := range cases {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			reply(w, c.status, c.body)
		}))
		_, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
		server.Close()
		if !errors.Is(err, c.want) || calls.Load() != c.calls {
			t.Errorf("%d: err = %v, calls = %d", c.status, err, calls.Load())
		}
	}
}

// A redirect would carry the code, and maybe the key, to a host the operator did not choose (ADR-0018).
func TestBrief_NeverFollowsARedirect(t *testing.T) {
	t.Parallel()
	var leaked atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Add(1) }))
	defer elsewhere.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	_, err := newModel(server, "m").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if probeErr := newModel(server, "m").Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) || !errors.Is(probeErr, entity.ErrBriefProviderUnavailable) {
		t.Errorf("Brief: %v, Probe: %v", err, probeErr)
	}
	if leaked.Load() != 0 {
		t.Fatalf("%d requests reached the other host", leaked.Load())
	}
}

func TestBrief_CancelStopsTheCall(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release) // runs first: frees the handler so Close does not wait on it
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	_, err := newModel(server, "team-model").Brief(ctx, entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// A brief may take minutes; a probe is one small read and must not hold its claim that long.
func TestProbe_HasAShortLimitOfItsOwn(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: deadlineSpy(func(r *http.Request) (*http.Response, error) {
		if at, ok := r.Context().Deadline(); !ok || time.Until(at) > 30*time.Second {
			t.Errorf("deadline = %v, %v", at, ok)
		}
		rec := httptest.NewRecorder()
		reply(rec, 200, modelsBody)
		return rec.Result(), nil
	})}
	if err := openai.New(openai.Config{APIKey: "k", Model: "team-model", BaseURL: "http://h/v1", HTTPClient: client}).Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
}

type deadlineSpy func(*http.Request) (*http.Response, error)

func (f deadlineSpy) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A self-hosted server may cut a prompt longer than its window without an error.
func TestBrief_APromptCutByTheServerIsNotABrief(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":16384}}`))
	}))
	defer server.Close()
	got, err := newModel(server, "m").Brief(context.Background(), entity.BriefPrompt{System: "s", User: strings.Repeat("x", 60_000), MaxOutputTokens: 10})
	if !errors.Is(err, entity.ErrBriefPromptCut) {
		t.Fatalf("Brief() = %+v, %v", got, err)
	}
}

// OpenAI's own API never cuts a prompt, and its models think against the limit; another server may
// have a small window, which a larger limit would not fit.
func TestBrief_OpenAIItselfGetsRoomForThinking(t *testing.T) {
	t.Parallel()
	for base, want := range map[string]float64{"https://api.openai.com/v1": 16_000, "http://ollama:11434/v1": 4000} {
		client := &http.Client{Transport: deadlineSpy(func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["max_completion_tokens"] != want {
				t.Errorf("%s: limit = %v, want %v", base, body["max_completion_tokens"], want)
			}
			rec := httptest.NewRecorder()
			reply(rec, 200, completionBody)
			return rec.Result(), nil
		})}
		if _, err := openai.New(openai.Config{APIKey: "k", Model: "m", BaseURL: base, HTTPClient: client}).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 4000}); err != nil {
			t.Fatal(err)
		}
	}
}

// A gateway may repeat the key it was sent; errors are logged and shown, so it never gets that far.
func TestBrief_AnErrorNeverRepeatsTheKey(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"x","message":"bad key sk-test here"}}`))
	}))
	defer server.Close()
	_, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if err == nil || strings.Contains(err.Error(), "sk-test") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_OverloadedWithoutATimeInventsNone(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"Overloaded","code":"server_is_overloaded"}}`))
	}))
	defer server.Close()
	_, err := newModel(server, "team-model").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || !retry.RetryAt.IsZero() {
		t.Fatalf("busy, with no time the provider did not give: %v", err)
	}
}
