package anthropic_test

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

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel/anthropic"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// Bodies replay the shapes the Messages and Models APIs answer with (docs.anthropic.com, 2026-12).
const (
	modelBody   = `{"type":"model","id":"claude-sonnet-5-5","display_name":"Claude Sonnet 5.5","created_at":"2026-10-01T00:00:00Z"}`
	messageBody = `{"id":"msg_01","type":"message","role":"assistant","model":"claude-sonnet-5-5","stop_reason":"end_turn",
		"content":[{"type":"text","text":"{\"summary\":[\"ok\"]}"}],"usage":{"input_tokens":10,"output_tokens":5}}`
	refusalBody = `{"id":"msg_02","type":"message","role":"assistant","model":"claude-sonnet-5-5","stop_reason":"refusal",
		"content":[],"usage":{"input_tokens":10,"output_tokens":0}}`
	cutBody = `{"id":"msg_03","type":"message","role":"assistant","model":"claude-sonnet-5-5","stop_reason":"max_tokens",
		"content":[{"type":"text","text":"{\"summary\":[\"o"}],"usage":{"input_tokens":10,"output_tokens":10}}`
	emptyBody = `{"id":"msg_04","type":"message","role":"assistant","model":"claude-sonnet-5-5","stop_reason":"end_turn",
		"content":[],"usage":{"input_tokens":10,"output_tokens":0}}`
	authError     = `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_1"}`
	permError     = `{"type":"error","error":{"type":"permission_error","message":"key cannot use this model"}}`
	notFoundError = `{"type":"error","error":{"type":"not_found_error","message":"model: claude-nope"}}`
	rateError     = `{"type":"error","error":{"type":"rate_limit_error","message":"rate limited"}}`
	overloadError = `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`
	// Seen live (2026-12-15) with a valid key of an organization that never bought credits: no error_code.
	noCredits      = `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API. Please go to Plans & Billing to upgrade or purchase credits."},"request_id":"req_2"}`
	ownLimit       = `{"type":"error","error":{"type":"invalid_request_error","message":"You have reached your specified API usage limits. You will regain access on 2027-01-01 at 00:00 UTC."}}`
	billing        = `{"type":"error","error":{"type":"billing_error","message":"Check your payment details"}}`
	tierCap        = `{"type":"error","error":{"type":"rate_limit_error","message":"You have reached your API usage limits: ...","details":{"error_code":"enforced_spend_limit_reached"}}}`
	contractCap    = `{"type":"error","error":{"type":"rate_limit_error","message":"limit","details":{"error_code":"contract_spend_limit_reached"}}}`
	invalidRequest = `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long"}}`
)

// sentKey: the SDK sends the key as a Bearer token (x-api-key in older releases).
func sentKey(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer sk-ant-test" || r.Header.Get("x-api-key") == "sk-ant-test"
}

func fastBackoff() resilience.BackoffConfig {
	return resilience.BackoffConfig{BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 3,
		SleepFunc: func(context.Context, time.Duration) error { return nil }}
}

func newModel(server *httptest.Server) *anthropic.Model {
	return anthropic.New(anthropic.Config{
		APIKey: "sk-ant-test", Model: "claude-sonnet-5-5", BaseURL: server.URL, HTTPClient: server.Client(), Backoff: fastBackoff(),
	})
}

func TestProbe_EachOutcome(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"ready", 200, modelBody, nil},
		{"key refused", 401, authError, entity.ErrBriefKeyRefused},
		{"key without access", 403, permError, entity.ErrBriefKeyRefused},
		{"model not found", 404, notFoundError, entity.ErrBriefModelNotFound},
		{"down", 500, `{"type":"error","error":{"type":"api_error","message":"boom"}}`, entity.ErrBriefProviderUnavailable},
		{"overloaded", 529, overloadError, entity.ErrBriefProviderUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models/claude-sonnet-5-5" || !sentKey(r) {
					t.Errorf("probe: %s %s", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer server.Close()
			err := newModel(server).Probe(context.Background())
			if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("Probe() = %v, want %v", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), "sk-ant-test") {
				t.Fatal("an error never shows the key")
			}
		})
	}
}

func TestProbe_Unreachable(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if err := newModel(server).Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_SendsThePromptAndReturnsTheText(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		var body struct {
			Model     string `json:"model"`
			MaxTokens int    `json:"max_tokens"`
			System    []struct {
				Text string `json:"text"`
			} `json:"system"`
			Messages []struct {
				Role    string `json:"role"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"messages"`
			Tools []any `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Model != "claude-sonnet-5-5" || body.MaxTokens != 16_000 || body.System[0].Text != "sys" ||
			body.Messages[0].Role != "user" || body.Messages[0].Content[0].Text != "usr" || len(body.Tools) != 0 {
			t.Errorf("request body = %+v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(messageBody))
	}))
	defer server.Close()
	got, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "sys", User: "usr", MaxOutputTokens: 4000})
	if err != nil || got.Text != `{"summary":["ok"]}` {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestBrief_RetriesOnlyWhatTheProviderSaysToRetry(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			w.Header().Set("retry-after", "1")
			w.WriteHeader(429)
			_, _ = w.Write([]byte(rateError))
			return
		}
		_, _ = w.Write([]byte(messageBody))
	}))
	defer server.Close()
	if _, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10}); err != nil {
		t.Fatalf("a rate limit with retry-after is retried: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestBrief_RateLimitedPastRetriesSaysWhen(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("retry-after", "30")
		w.WriteHeader(529)
		_, _ = w.Write([]byte(overloadError))
	}))
	defer server.Close()
	_, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || time.Until(retry.RetryAt) < 20*time.Second {
		t.Fatalf("err = %v, want a retry time from retry-after", err)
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
	_, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if probeErr := newModel(server).Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) || !errors.Is(probeErr, entity.ErrBriefProviderUnavailable) {
		t.Errorf("Brief: %v, Probe: %v", err, probeErr)
	}
	if leaked.Load() != 0 {
		t.Fatalf("%d requests reached the other host", leaked.Load())
	}
}

func TestBrief_MapsFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		status int
		body   string
		want   error
	}{
		{401, authError, entity.ErrBriefKeyRefused},
		{404, notFoundError, entity.ErrBriefModelNotFound},
		{400, invalidRequest, entity.ErrBriefProviderUnavailable},
		{400, noCredits, entity.ErrBriefNoCredits},
		{400, ownLimit, entity.ErrBriefNoCredits},
		{402, billing, entity.ErrBriefNoCredits},
		{429, tierCap, entity.ErrBriefNoCredits},
		{429, contractCap, entity.ErrBriefNoCredits},
		{200, refusalBody, entity.ErrBriefProviderUnavailable},
		{200, cutBody, entity.ErrBriefProviderUnavailable},
		{200, emptyBody, entity.ErrBriefProviderUnavailable},
	}
	for _, c := range cases {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		_, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
		server.Close()
		if !errors.Is(err, c.want) {
			t.Errorf("%d: err = %v, want %v", c.status, err, c.want)
		}
		if calls.Load() != 1 {
			t.Errorf("%d: a failure the provider did not ask to retry is not repeated (calls = %d)", c.status, calls.Load())
		}
	}
}

// A self-hosted server may cut a prompt longer than its window without an error.
func TestBrief_APromptCutByTheServerIsNotABrief(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"m","stop_reason":"end_turn","content":[{"type":"text","text":"{}"}],"usage":{"input_tokens":384,"cache_read_input_tokens":15000,"cache_creation_input_tokens":1000,"output_tokens":1}}`))
	}))
	defer server.Close()
	got, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: strings.Repeat("x", 60_000), MaxOutputTokens: 10})
	if !errors.Is(err, entity.ErrBriefPromptCut) {
		t.Fatalf("Brief() = %+v, %v", got, err)
	}
}

func TestModel_BriefMayTakeMinutesAProbeMayNot(t *testing.T) {
	t.Parallel()
	var left []time.Duration
	client := &http.Client{Transport: spy(func(r *http.Request) (*http.Response, error) {
		at, _ := r.Context().Deadline()
		left = append(left, time.Until(at))
		body := modelBody
		if r.Method == http.MethodPost {
			body = messageBody
		}
		rec := httptest.NewRecorder()
		rec.Header().Set("Content-Type", "application/json")
		_, _ = rec.WriteString(body)
		return rec.Result(), nil
	})}
	m := anthropic.New(anthropic.Config{APIKey: "k", Model: "claude-sonnet-5-5", HTTPClient: client, Backoff: fastBackoff()})
	if err := m.Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10}); err != nil {
		t.Fatal(err)
	}
	if len(left) != 2 || left[0] > 30*time.Second || left[0] <= 0 || left[1] < 3*time.Minute || left[1] > entity.BriefCallTimeout {
		t.Fatalf("time left for the probe and the brief: %v", left)
	}
}

type spy func(*http.Request) (*http.Response, error)

func (f spy) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A gateway may repeat the key it was sent; errors are logged and shown, so it never gets that far.
func TestBrief_AnErrorNeverRepeatsTheKey(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"x","message":"bad key sk-ant-test here"}}`))
	}))
	defer server.Close()
	_, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if err == nil || strings.Contains(err.Error(), "sk-ant-test") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_OverloadedWithoutATimeInventsNone(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`))
	}))
	defer server.Close()
	_, err := newModel(server).Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || !retry.RetryAt.IsZero() {
		t.Fatalf("busy, with no time the provider did not give: %v", err)
	}
}
