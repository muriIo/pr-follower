package gemini_test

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

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel/gemini"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// keyInvalid and denied are trimmed from what the Gemini API answered on 2026-12-15 (a wrong key is
// a 400, not a 401); the other bodies follow its API reference.
const (
	modelBody      = `{"name":"models/gemini-3.8-flash","displayName":"Gemini 3.8 Flash","outputTokenLimit":65536,"supportedGenerationMethods":["generateContent","countTokens"]}`
	embeddingBody  = `{"name":"models/gemini-3.8-flash","supportedGenerationMethods":["embedContent"]}`
	answerBody     = `{"candidates":[{"content":{"role":"model","parts":[{"text":"planning","thought":true},{"text":"{\"summary\":"},{"text":"[\"ok\"]}"}]},"finishReason":"STOP"}]}`
	keyInvalid     = `{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"API_KEY_INVALID","domain":"googleapis.com"}]}}`
	denied         = `{"error":{"code":403,"message":"Permission denied on the service.","status":"PERMISSION_DENIED"}}`
	notFound       = `{"error":{"code":404,"message":"models/nope is not found for API version v1beta","status":"NOT_FOUND"}}`
	tooLong        = `{"error":{"code":400,"message":"The input token count exceeds the maximum","status":"INVALID_ARGUMENT"}}`
	noCredit       = `{"error":{"code":402,"message":"Prepay credit is depleted","status":"PAYMENT_REQUIRED"}}`
	limitedShort   = `{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"1.5s"}]}}`
	limitedLong    = `{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"120s"}]}}`
	promptBlocked  = `{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`
	answerBlocked  = `{"candidates":[{"finishReason":"SAFETY"}]}`
	answerCut      = `{"candidates":[{"content":{"parts":[{"text":"{\"summary\":[\"o"}]},"finishReason":"MAX_TOKENS"}]}`
	onlyThoughts   = `{"candidates":[{"content":{"parts":[{"text":"planning","thought":true}]},"finishReason":"STOP"}]}`
	nothingAtAll   = `{}`
	proxyLoginPage = `<html>login</html>`
)

func newModel(server *httptest.Server, model string) *gemini.Model {
	return gemini.New(gemini.Config{
		APIKey: "AIza-test", Model: model, BaseURL: server.URL, HTTPClient: server.Client(),
		Backoff: resilience.BackoffConfig{BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 3,
			SleepFunc: func(context.Context, time.Duration) error { return nil }},
	})
}

func reply(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func prompt() entity.BriefPrompt {
	return entity.BriefPrompt{System: "sys", User: "data", MaxOutputTokens: 4000}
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
		{"key refused", 400, keyInvalid, entity.ErrBriefKeyRefused},
		{"key without access", 403, denied, entity.ErrBriefKeyRefused},
		{"unauthorized", 401, `{"error":{"message":"no"}}`, entity.ErrBriefKeyRefused},
		{"model not served", 404, notFound, entity.ErrBriefModelNotFound},
		{"model that does not write text", 200, embeddingBody, entity.ErrBriefModelNotFound},
		{"a gateway without the route", 404, proxyLoginPage, entity.ErrBriefProviderUnavailable},
		{"not an api", 200, proxyLoginPage, entity.ErrBriefProviderUnavailable},
		{"down", 502, "bad gateway", entity.ErrBriefProviderUnavailable},
		{"another bad request", 400, tooLong, entity.ErrBriefProviderUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/v1beta/models/gemini-3.8-flash" || r.Header.Get("x-goog-api-key") != "AIza-test" || r.URL.RawQuery != "" {
					t.Errorf("probe: %s %s (the key goes in a header, never in the URL)", r.Method, r.URL)
				}
				reply(w, c.status, c.body)
			}))
			defer server.Close()
			err := newModel(server, "gemini-3.8-flash").Probe(context.Background())
			if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("Probe() = %v, want %v", err, c.want)
			}
			if err != nil && strings.Contains(err.Error(), "AIza-test") {
				t.Fatal("an error never shows the key")
			}
		})
	}
}

func TestProbe_Unreachable(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	if err := newModel(server, "m").Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_SendsThePromptAndReturnsOnlyTheAnswer(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1beta/models/gemini-3.8-flash:generateContent" || r.Header.Get("x-goog-api-key") != "AIza-test" {
			t.Errorf("brief: %s %s", r.Method, r.URL.Path)
		}
		type content struct {
			Role  string
			Parts []struct{ Text string }
		}
		var body struct {
			SystemInstruction content `json:"system_instruction"`
			Contents          []content
			Tools             any
			GenerationConfig  struct{ MaxOutputTokens int }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if len(body.SystemInstruction.Parts) != 1 || body.SystemInstruction.Parts[0].Text != "sys" ||
			len(body.Contents) != 1 || body.Contents[0].Role != "user" || body.Contents[0].Parts[0].Text != "data" || body.Tools != nil {
			t.Errorf("request body: %+v", body)
		}
		if body.GenerationConfig.MaxOutputTokens < 12_000 {
			t.Errorf("thinking counts against the limit, so it needs room: %d", body.GenerationConfig.MaxOutputTokens)
		}
		reply(w, 200, answerBody)
	}))
	defer server.Close()
	for _, name := range []string{"gemini-3.8-flash", "models/gemini-3.8-flash"} { // both spellings are in Google's docs
		got, err := newModel(server, name).Brief(context.Background(), prompt())
		if err != nil || got.Text != `{"summary":["ok"]}` {
			t.Fatalf("Brief() = %+v, %v", got, err)
		}
	}
}

func TestBrief_MapsFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"key refused", 400, keyInvalid, entity.ErrBriefKeyRefused},
		{"model gone", 404, notFound, entity.ErrBriefModelNotFound},
		{"prompt too long", 400, tooLong, entity.ErrBriefProviderUnavailable},
		{"no credit", 402, noCredit, entity.ErrBriefNoCredits},
		{"broken", 500, `{"error":{"message":"boom"}}`, entity.ErrBriefProviderUnavailable},
		{"prompt blocked", 200, promptBlocked, entity.ErrBriefProviderUnavailable},
		{"answer blocked", 200, answerBlocked, entity.ErrBriefProviderUnavailable},
		{"answer cut", 200, answerCut, entity.ErrBriefProviderUnavailable},
		{"only thoughts", 200, onlyThoughts, entity.ErrBriefProviderUnavailable},
		{"nothing", 200, nothingAtAll, entity.ErrBriefProviderUnavailable},
		{"not an api", 200, proxyLoginPage, entity.ErrBriefProviderUnavailable},
	}
	for _, c := range cases {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			reply(w, c.status, c.body)
		}))
		_, err := newModel(server, "m").Brief(context.Background(), prompt())
		server.Close()
		if !errors.Is(err, c.want) || calls.Load() != 1 {
			t.Errorf("%s: err = %v, calls = %d (a paid POST is not repeated)", c.name, err, calls.Load())
		}
	}
}

func TestBrief_WaitsOnlyAsLongAsToldAndNotLong(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			reply(w, 429, limitedShort)
			return
		}
		reply(w, 200, answerBody)
	}))
	defer server.Close()
	if _, err := newModel(server, "m").Brief(context.Background(), prompt()); err != nil || calls.Load() != 2 {
		t.Fatalf("a short retryDelay is waited for: %v, calls = %d", err, calls.Load())
	}

	long := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w, 429, limitedLong) }))
	defer long.Close()
	_, err := newModel(long, "m").Brief(context.Background(), prompt())
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || time.Until(retry.RetryAt) < time.Minute {
		t.Fatalf("a long one is reported with its time: %v", err)
	}
}

func TestBrief_CancelStopsTheCall(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if _, err := newModel(server, "m").Brief(ctx, prompt()); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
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
	_, err := newModel(server, "m").Brief(context.Background(), prompt())
	if probeErr := newModel(server, "m").Probe(context.Background()); !errors.Is(err, entity.ErrBriefProviderUnavailable) || !errors.Is(probeErr, entity.ErrBriefProviderUnavailable) {
		t.Errorf("Brief: %v, Probe: %v", err, probeErr)
	}
	if leaked.Load() != 0 {
		t.Fatalf("%d requests reached the other host", leaked.Load())
	}
}

func TestNew_DefaultsToGooglesHost(t *testing.T) {
	t.Parallel()
	var asked string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = r.URL.String()
		rec := httptest.NewRecorder()
		reply(rec, 200, modelBody)
		return rec.Result(), nil
	})}
	if err := gemini.New(gemini.Config{APIKey: "k", Model: "gemini-3.8-flash", HTTPClient: client}).Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := "https://generativelanguage.googleapis.com/v1beta/models/gemini-3.8-flash"; asked != want {
		t.Fatalf("asked %s, want %s", asked, want)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A brief may take minutes; a probe is one small read and must not hold its claim that long.
func TestProbe_HasAShortLimitOfItsOwn(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if at, ok := r.Context().Deadline(); !ok || time.Until(at) > 30*time.Second {
			t.Errorf("deadline = %v, %v", at, ok)
		}
		rec := httptest.NewRecorder()
		reply(rec, 200, modelBody)
		return rec.Result(), nil
	})}
	if err := gemini.New(gemini.Config{APIKey: "k", Model: "m", HTTPClient: client}).Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A self-hosted server may cut a prompt longer than its window without an error.
func TestBrief_APromptCutByTheServerIsNotABrief(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"{}"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":16384}}`))
	}))
	defer server.Close()
	got, err := newModel(server, "m").Brief(context.Background(), entity.BriefPrompt{System: "s", User: strings.Repeat("x", 60_000), MaxOutputTokens: 10})
	if !errors.Is(err, entity.ErrBriefPromptCut) {
		t.Fatalf("Brief() = %+v, %v", got, err)
	}
}

// A gateway may repeat the key it was sent; errors are logged and shown, so it never gets that far.
func TestBrief_AnErrorNeverRepeatsTheKey(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"x","message":"bad key AIza-test here"}}`))
	}))
	defer server.Close()
	_, err := newModel(server, "m").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if err == nil || strings.Contains(err.Error(), "AIza-test") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_OverloadedWithoutATimeInventsNone(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"code":503,"message":"This model is currently experiencing high demand.","status":"UNAVAILABLE"}}`))
	}))
	defer server.Close()
	_, err := newModel(server, "m").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	var retry *entity.BriefRetryError
	if !errors.As(err, &retry) || !retry.RetryAt.IsZero() {
		t.Fatalf("busy, with no time the provider did not give: %v", err)
	}
}
