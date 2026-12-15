package opencode_test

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

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel/opencode"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// The model list and both refusals are trimmed from what opencode.ai answered on 2026-12-15; the
// other bodies follow its API docs (opencode.ai/docs/console/api).
const (
	meBody     = `{"workspace":{"id":"wrk_1","name":"acme"},"credential":{"kind":"service_key"},"effective_role":"member"}`
	modelsBody = `{"object":"list","data":[
		{"id":"kimi-k3","object":"model","type":"chat","cost":{"text":{"input":{"price":3},"output":{"price":15}}}},
		{"id":"no-price","object":"model","type":"chat"},
		{"id":"big-pickle","object":"model","type":"chat","cost":{"text":{"input":{"price":0},"output":{"price":0}}}},
		{"id":"qwen3-embedding-8b","object":"model","type":"embedding","cost":{"text":{"input":{"price":1}}}}]}`
	completionBody = `{"id":"gen-1","object":"chat.completion","created":1,"model":"kimi-k3",
		"choices":[{"index":0,"message":{"role":"assistant","content":"{\"summary\":[\"ok\"]}","reasoning_content":"thinking"},"finish_reason":"stop"}]}`
	meRefused   = `{"error":{"code":"unauthorized","message":"The credential is missing, invalid, or expired.","hint":"Send Authorization: Bearer <api-key> with a valid API key."}}`
	noBalance   = `{"type":"error","error":{"type":"CreditsError","message":"Insufficient balance"}}`
	chatRefused = `{"error":{"type":"authentication_error","message":"Invalid credential"}}`
)

func newModel(server *httptest.Server, model string) *opencode.Model {
	return opencode.New(opencode.Config{
		APIKey: "oc_sk_test", Model: model, Origin: server.URL, HTTPClient: server.Client(),
		Backoff: resilience.BackoffConfig{BaseDelay: time.Millisecond, MaxDelay: 2 * time.Millisecond, MaxAttempts: 3,
			SleepFunc: func(context.Context, time.Duration) error { return nil }},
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
		name     string
		model    string
		meStatus int
		me       string
		status   int
		models   string
		want     error
		says     string
	}{
		{"ready", "kimi-k3", 200, meBody, 200, modelsBody, nil, ""},
		{"a model without a listed price is not taken for free", "no-price", 200, meBody, 200, modelsBody, nil, ""},
		// The model list answers 200 to any key, so only the credential read can tell.
		{"key refused though the list is public", "kimi-k3", 401, meRefused, 200, modelsBody, entity.ErrBriefKeyRefused, "invalid"},
		{"model not served", "nope", 200, meBody, 200, modelsBody, entity.ErrBriefModelNotFound, "nope"},
		{"free model", "big-pickle", 200, meBody, 200, modelsBody, entity.ErrBriefModelNotFound, "free"},
		{"not a chat model", "qwen3-embedding-8b", 200, meBody, 200, modelsBody, entity.ErrBriefModelNotFound, "embedding"},
		{"key check down", "kimi-k3", 502, "bad gateway", 200, modelsBody, entity.ErrBriefProviderUnavailable, ""},
		{"list down", "kimi-k3", 200, meBody, 503, "", entity.ErrBriefProviderUnavailable, ""},
		{"list is not an api", "kimi-k3", 200, meBody, 200, "<html>", entity.ErrBriefProviderUnavailable, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer oc_sk_test" {
					t.Errorf("a probe only reads, with the key: %s %s", r.Method, r.URL.Path)
				}
				switch r.URL.Path {
				case "/console/api/v2/me":
					reply(w, c.meStatus, c.me)
				case "/inference/openai/v1/models":
					reply(w, c.status, c.models)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			err := newModel(server, c.model).Probe(context.Background())
			if (c.want == nil) != (err == nil) || (c.want != nil && !errors.Is(err, c.want)) {
				t.Fatalf("Probe() = %v, want %v", err, c.want)
			}
			if err != nil && (!strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), "oc_sk_test")) {
				t.Fatalf("the error says %q and never the key: %v", c.says, err)
			}
		})
	}
}

func TestProbe_Canceled(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w, 200, meBody) }))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := newModel(server, "kimi-k3").Probe(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestBrief_SendsChatCompletionsWithRoomForReasoning(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/inference/openai/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer oc_sk_test" {
			t.Errorf("brief: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		// Most models here think before they answer, and thinking counts against the limit.
		if limit, _ := body["max_completion_tokens"].(float64); body["model"] != "kimi-k3" || limit < 12_000 || body["tools"] != nil {
			t.Errorf("request body: %v", body)
		}
		reply(w, 200, completionBody)
	}))
	defer server.Close()
	got, err := newModel(server, "kimi-k3").Brief(context.Background(), entity.BriefPrompt{System: "sys", User: "data", MaxOutputTokens: 4000})
	if err != nil || got.Text != `{"summary":["ok"]}` {
		t.Fatalf("the answer without its reasoning: %+v, %v", got, err)
	}
}

func TestBrief_KeyRefusedIsNotRetried(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		reply(w, 401, chatRefused)
	}))
	defer server.Close()
	_, err := newModel(server, "kimi-k3").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if !errors.Is(err, entity.ErrBriefKeyRefused) || calls.Load() != 1 {
		t.Fatalf("err = %v, calls = %d", err, calls.Load())
	}
}

func TestBrief_NoBalanceIsNotRetried(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		reply(w, 402, noBalance)
	}))
	defer server.Close()
	_, err := newModel(server, "kimi-k3").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if !errors.Is(err, entity.ErrBriefNoCredits) || calls.Load() != 1 {
		t.Fatalf("err = %v, calls = %d", err, calls.Load())
	}
}

func TestNew_DefaultsToOpenCodesOwnHost(t *testing.T) {
	t.Parallel()
	var asked []string
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		rec := httptest.NewRecorder()
		if strings.HasSuffix(r.URL.Path, "/me") {
			reply(rec, 200, meBody)
		} else {
			reply(rec, 200, modelsBody)
		}
		return rec.Result(), nil
	})}
	if err := opencode.New(opencode.Config{APIKey: "k", Model: "kimi-k3", HTTPClient: client}).Probe(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "https://opencode.ai/console/api/v2/me https://opencode.ai/inference/openai/v1/models"
	if got := strings.Join(asked, " "); got != want {
		t.Fatalf("asked %s, want %s", got, want)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A gateway may repeat the key it was sent; errors are logged and shown, so it never gets that far.
func TestBrief_AnErrorNeverRepeatsTheKey(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"x","message":"bad key oc_sk_test here"}}`))
	}))
	defer server.Close()
	_, err := newModel(server, "kimi-k3").Brief(context.Background(), entity.BriefPrompt{System: "s", User: "u", MaxOutputTokens: 10})
	if err == nil || strings.Contains(err.Error(), "oc_sk_test") || !strings.Contains(err.Error(), "bad key") {
		t.Fatalf("err = %v", err)
	}
}
