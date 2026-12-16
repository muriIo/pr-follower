// Package gemini is the "Brief me" provider adapter for Google's Gemini API (generateContent,
// ADR-0018). Briefs go only to Google, or to the gateway in BRIEF_BASE_URL, with the operator's key.
package gemini

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// DefaultHost is Google's API host, used without a BRIEF_BASE_URL.
const DefaultHost = "generativelanguage.googleapis.com"

const apiVersion = "/v1beta"

// maxRetryWait is the longest wait the provider may ask for inside a request; a longer one is
// reported with its time so the reader can come back.
const maxRetryWait = 10 * time.Second

// maxBody caps what is read from the provider.
const maxBody = 8 << 20

// Config is the operator's setting. APIKey is a secret: it is sent only to BaseURL, in a header, and
// never logged. BaseURL is the root, with or without "/v1beta".
type Config struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
	Backoff    resilience.BackoffConfig
}

// Model is the port.BriefModel for Gemini.
type Model struct {
	cfg      Config
	modelURL string
	host     string
	http     *http.Client
}

var _ port.BriefModel = (*Model)(nil)

// New builds the adapter.
func New(cfg Config) *Model {
	base := cfg.BaseURL
	if base == "" {
		base = "https://" + DefaultHost
	}
	base = strings.TrimSuffix(strings.TrimRight(base, "/"), apiVersion)
	host := "the provider"
	if u, err := url.Parse(base); err == nil && u.Host != "" {
		host = u.Host
	}
	return &Model{
		cfg: cfg, host: host, http: briefmodel.Client(cfg.HTTPClient),
		modelURL: base + apiVersion + "/models/" + url.PathEscape(strings.TrimPrefix(cfg.Model, "models/")),
	}
}

// Probe reads the configured model: it spends no tokens and proves the API answers, the key is
// accepted and the model writes text. A GET, so it is retried (ADR-0006).
func (m *Model) Probe(ctx context.Context) error {
	body, err := resilience.Retry(ctx, m.cfg.Backoff, func(reqCtx context.Context) ([]byte, error) {
		return m.call(reqCtx, http.MethodGet, m.modelURL, nil)
	})
	if err != nil {
		return err
	}
	var model struct {
		Name    string   `json:"name"`
		Methods []string `json:"supportedGenerationMethods"`
	}
	if err := json.Unmarshal(body, &model); err != nil || model.Name == "" {
		return fmt.Errorf("%w: %s did not answer with a model", entity.ErrBriefProviderUnavailable, m.host)
	}
	if len(model.Methods) > 0 && !slices.Contains(model.Methods, "generateContent") {
		return fmt.Errorf("%w: %q does not write text (no generateContent)", entity.ErrBriefModelNotFound, m.cfg.Model)
	}
	return nil
}

type part struct {
	Text    string `json:"text"`
	Thought bool   `json:"thought,omitempty"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

// generateRequest has no tools: the model can only answer text.
type generateRequest struct {
	SystemInstruction content          `json:"system_instruction"`
	Contents          []content        `json:"contents"`
	GenerationConfig  generationConfig `json:"generationConfig"`
}

type generationConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens"`
}

type generateResponse struct {
	Candidates []struct {
		Content      content `json:"content"`
		FinishReason string  `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount int64 `json:"promptTokenCount"`
	} `json:"usageMetadata"`
}

// Brief sends the prompt (generateContent). A POST that costs money, so it is repeated only when the
// provider said it was not processed and when to come back (ADR-0011).
func (m *Model) Brief(ctx context.Context, prompt entity.BriefPrompt) (entity.BriefText, error) {
	if ctx.Err() != nil {
		return entity.BriefText{}, context.Cause(ctx)
	}
	payload, err := json.Marshal(generateRequest{
		SystemInstruction: content{Parts: []part{{Text: prompt.System}}},
		Contents:          []content{{Role: "user", Parts: []part{{Text: prompt.User}}}},
		GenerationConfig:  generationConfig{MaxOutputTokens: prompt.MaxOutputTokens + briefmodel.ThinkingTokens},
	})
	if err != nil {
		return entity.BriefText{}, fmt.Errorf("%w: encode the request: %w", entity.ErrBriefProviderUnavailable, err)
	}
	body, err := resilience.RetryNonIdempotent(ctx, m.cfg.Backoff, func(reqCtx context.Context) ([]byte, error) {
		return m.call(reqCtx, http.MethodPost, m.modelURL+":generateContent", payload)
	})
	if err != nil {
		return entity.BriefText{}, err
	}
	var resp generateResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return entity.BriefText{}, fmt.Errorf("%w: %s did not answer with a completion", entity.ErrBriefProviderUnavailable, m.host)
	}
	if m.cfg.BaseURL != "" { // the operator's own server or gateway
		if err := briefmodel.CheckPromptRead(prompt, resp.UsageMetadata.PromptTokenCount); err != nil {
			return entity.BriefText{}, err
		}
	}
	if reason := resp.PromptFeedback.BlockReason; reason != "" {
		return entity.BriefText{}, fmt.Errorf("%w: the model declined to write this brief (%s)", entity.ErrBriefProviderUnavailable, reason)
	}
	if len(resp.Candidates) == 0 {
		return entity.BriefText{}, fmt.Errorf("%w: the model answered no text", entity.ErrBriefProviderUnavailable)
	}
	answer := resp.Candidates[0]
	switch answer.FinishReason {
	case "STOP", "":
	case "MAX_TOKENS":
		return entity.BriefText{}, fmt.Errorf("%w: the model reached its output limit before finishing the brief", entity.ErrBriefProviderUnavailable)
	default: // SAFETY, RECITATION, PROHIBITED_CONTENT and the like: what is there is not a whole brief
		return entity.BriefText{}, fmt.Errorf("%w: the model declined to write this brief (%s)", entity.ErrBriefProviderUnavailable, answer.FinishReason)
	}
	var text strings.Builder
	for _, p := range answer.Content.Parts {
		if !p.Thought {
			text.WriteString(p.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return entity.BriefText{}, fmt.Errorf("%w: the model answered no text", entity.ErrBriefProviderUnavailable)
	}
	return entity.BriefText{Text: text.String()}, nil
}

// apiError is Google's error body.
type apiError struct {
	Error struct {
		Message string `json:"message"`
		Status  string `json:"status"`
		Details []struct {
			Reason     string `json:"reason"`
			RetryDelay string `json:"retryDelay"`
		} `json:"details"`
	} `json:"error"`
}

// call sends one request and maps any failure to an entity.ErrBrief* kind (ADR-0013 carried to the
// provider by ADR-0018), marked for resilience: retryable (a GET), retry-after, or permanent.
func (m *Model) call(ctx context.Context, method, target string, payload []byte) ([]byte, error) {
	idempotent := method == http.MethodGet
	var reqBody io.Reader
	if payload != nil {
		reqBody = bytes.NewReader(payload)
	}
	reqCtx := ctx
	if idempotent {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, briefmodel.ProbeTimeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, method, target, reqBody)
	if err != nil {
		return nil, resilience.Permanent(fmt.Errorf("%w: build the request to %s", entity.ErrBriefProviderUnavailable, m.host))
	}
	req.Header.Set("x-goog-api-key", m.cfg.APIKey) // never ?key=, which ends up in access logs
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, resilience.Permanent(context.Cause(ctx))
		}
		wrapped := fmt.Errorf("%w: %s did not answer", entity.ErrBriefProviderUnavailable, m.host)
		if idempotent {
			return nil, wrapped
		}
		return nil, resilience.Permanent(wrapped)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		if ctx.Err() != nil {
			return nil, resilience.Permanent(context.Cause(ctx))
		}
		return nil, resilience.Permanent(fmt.Errorf("%w: read the answer of %s", entity.ErrBriefProviderUnavailable, m.host))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	return nil, m.classify(resp, body, idempotent)
}

func (m *Model) classify(resp *http.Response, body []byte, idempotent bool) error {
	var e apiError
	_ = json.Unmarshal(body, &e) // not Google's shape (a proxy page): the status alone decides
	detail := e.Error.Message
	if detail == "" {
		detail = http.StatusText(resp.StatusCode)
	}
	detail = briefmodel.Detail(detail, m.cfg.APIKey)
	keyInvalid := false
	for _, d := range e.Error.Details {
		keyInvalid = keyInvalid || d.Reason == "API_KEY_INVALID"
	}
	switch {
	case keyInvalid, resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		// A wrong key is a 400 here, told apart from a bad request only by its reason.
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefKeyRefused, detail))
	case resp.StatusCode == http.StatusPaymentRequired: // the Prepay balance is empty
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefNoCredits, detail))
	case resp.StatusCode == http.StatusNotFound && e.Error.Status == "NOT_FOUND":
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefModelNotFound, detail))
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusServiceUnavailable:
		wait, told := retryDelay(resp.Header, e)
		retry := &entity.BriefRetryError{Detail: detail}
		if told {
			retry.RetryAt = time.Now().Add(wait)
		}
		if told && wait <= maxRetryWait {
			return resilience.RetryAfter(retry, wait)
		}
		if idempotent {
			return retry
		}
		return resilience.Permanent(retry)
	}
	wrapped := fmt.Errorf("%w: %s answered %s (status %d)", entity.ErrBriefProviderUnavailable, m.host, detail, resp.StatusCode)
	if idempotent && resp.StatusCode >= 500 {
		return wrapped
	}
	return resilience.Permanent(wrapped)
}

// retryDelay is when to come back: the body's RetryInfo ("34s"), else Retry-After in seconds
// (false without either).
func retryDelay(h http.Header, e apiError) (time.Duration, bool) {
	for _, d := range e.Error.Details {
		if wait, err := time.ParseDuration(d.RetryDelay); err == nil && wait >= 0 {
			return wait, true
		}
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, true
	}
	return 0, false
}
