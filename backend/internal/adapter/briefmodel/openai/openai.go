// Package openai is the "Brief me" provider adapter for OpenAI-compatible Chat Completions APIs
// (ADR-0018): OpenAI itself, gateways such as LiteLLM, or a self-hosted vLLM or Ollama. Briefs go
// only to the operator's BRIEF_BASE_URL, with their key and model.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// DefaultHost is OpenAI's own API host, for an operator who points BRIEF_BASE_URL at it.
const DefaultHost = "api.openai.com"

// maxRetryWait is the longest Retry-After waited for inside a request; a longer one is reported
// with its time so the reader can come back.
const maxRetryWait = 10 * time.Second

// maxBody caps what is read from the provider (a model list or one completion).
const maxBody = 8 << 20

// Config is the operator's setting. APIKey is a secret: it is sent only to BaseURL and never logged.
// BaseURL is the API root the server documents, "/v1" included (https://api.openai.com/v1).
type Config struct {
	APIKey  string
	Model   string
	BaseURL string
	// Hosted says BaseURL is the provider's own service, as it is for OpenAI's host: its models get
	// room to think, and it refuses a prompt that is too long. Any other server may have a small
	// window, which a larger answer limit would not fit, and may cut the prompt without saying so.
	Hosted     bool
	HTTPClient *http.Client
	Backoff    resilience.BackoffConfig
}

// Model is the port.BriefModel for an OpenAI-compatible API.
type Model struct {
	cfg  Config
	base string
	http *http.Client
}

var _ port.BriefModel = (*Model)(nil)

// New builds the adapter.
func New(cfg Config) *Model {
	m := &Model{cfg: cfg, base: strings.TrimRight(cfg.BaseURL, "/"), http: briefmodel.Client(cfg.HTTPClient)}
	m.cfg.Hosted = cfg.Hosted || m.host() == DefaultHost
	return m
}

// Probe lists the served models (GET /models) and looks for the configured one: it spends no tokens
// and proves the API answers, the key is accepted and the model is served. A GET, so it is retried.
func (m *Model) Probe(ctx context.Context) error {
	body, err := m.Get(ctx, m.base+"/models")
	if err != nil {
		return err
	}
	var list struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return fmt.Errorf("%w: %s did not answer with a model list", entity.ErrBriefProviderUnavailable, m.host())
	}
	for _, model := range list.Data {
		if model.ID == m.cfg.Model {
			return nil
		}
	}
	return fmt.Errorf("%w: %s does not serve %q", entity.ErrBriefModelNotFound, m.host(), m.cfg.Model)
}

// Get is one authenticated read, retried, with its failures as entity.ErrBrief* kinds. Exported for
// the adapters built on this one; it sends the key, so url must be the same provider's.
func (m *Model) Get(ctx context.Context, url string) ([]byte, error) {
	return resilience.Retry(ctx, m.cfg.Backoff, func(reqCtx context.Context) ([]byte, error) {
		return m.call(reqCtx, http.MethodGet, url, nil, true)
	})
}

// chatRequest has no tools and no streaming: the model can only answer text, in one piece.
type chatRequest struct {
	Model               string        `json:"model"`
	Messages            []chatMessage `json:"messages"`
	MaxCompletionTokens int           `json:"max_completion_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens int64 `json:"prompt_tokens"`
	} `json:"usage"`
}

// Brief sends the prompt (POST /chat/completions). A POST that costs money, so it is repeated only
// when the provider said it was not processed (a rate limit with Retry-After, ADR-0011).
func (m *Model) Brief(ctx context.Context, prompt entity.BriefPrompt) (entity.BriefText, error) {
	if err := ctx.Err(); err != nil {
		return entity.BriefText{}, context.Cause(ctx)
	}
	limit := prompt.MaxOutputTokens
	if m.cfg.Hosted {
		limit += briefmodel.ThinkingTokens
	}
	payload, err := json.Marshal(chatRequest{
		Model: m.cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: prompt.System},
			{Role: "user", Content: prompt.User},
		},
		MaxCompletionTokens: limit,
	})
	if err != nil {
		return entity.BriefText{}, fmt.Errorf("%w: encode the request: %w", entity.ErrBriefProviderUnavailable, err)
	}
	body, err := resilience.RetryNonIdempotent(ctx, m.cfg.Backoff, func(reqCtx context.Context) ([]byte, error) {
		return m.call(reqCtx, http.MethodPost, m.base+"/chat/completions", payload, false)
	})
	if err != nil {
		return entity.BriefText{}, err
	}
	var resp chatResponse
	if err := json.Unmarshal(body, &resp); err != nil || len(resp.Choices) == 0 {
		return entity.BriefText{}, fmt.Errorf("%w: %s did not answer with a completion", entity.ErrBriefProviderUnavailable, m.host())
	}
	if !m.cfg.Hosted {
		if err := briefmodel.CheckPromptRead(prompt, resp.Usage.PromptTokens); err != nil {
			return entity.BriefText{}, err
		}
	}
	choice := resp.Choices[0]
	if (choice.Message.Refusal != nil && *choice.Message.Refusal != "") || choice.FinishReason == "content_filter" {
		return entity.BriefText{}, fmt.Errorf("%w: the model declined to write this brief", entity.ErrBriefProviderUnavailable)
	}
	if choice.FinishReason == "length" {
		return entity.BriefText{}, fmt.Errorf("%w: the model reached its output limit before finishing the brief", entity.ErrBriefProviderUnavailable)
	}
	if choice.Message.Content == nil || strings.TrimSpace(*choice.Message.Content) == "" {
		return entity.BriefText{}, fmt.Errorf("%w: the model answered no text", entity.ErrBriefProviderUnavailable)
	}
	return entity.BriefText{Text: *choice.Message.Content}, nil
}

// apiError is the error body OpenAI-compatible servers answer with.
type apiError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// call sends one request and maps any failure to an entity.ErrBrief* kind (ADR-0013 carried to the
// provider by ADR-0018), marked for resilience: retryable (idempotent), retry-after, or permanent.
func (m *Model) call(ctx context.Context, method, target string, payload []byte, idempotent bool) ([]byte, error) {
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
		return nil, resilience.Permanent(fmt.Errorf("%w: build the request to %s", entity.ErrBriefProviderUnavailable, m.host()))
	}
	req.Header.Set("Authorization", "Bearer "+m.cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.http.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, resilience.Permanent(context.Cause(ctx))
		}
		// No answer at all (DNS, refused connection, timeout). The URL error is left out: it names
		// the path only, never the key, but the host says enough.
		wrapped := fmt.Errorf("%w: %s did not answer", entity.ErrBriefProviderUnavailable, m.host())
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
		return nil, resilience.Permanent(fmt.Errorf("%w: read the answer of %s", entity.ErrBriefProviderUnavailable, m.host()))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, nil
	}
	detail := briefmodel.Detail(errorDetail(body, resp.StatusCode), m.cfg.APIKey)
	if noCredits(body, resp.StatusCode) {
		return nil, resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefNoCredits, detail))
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefKeyRefused, detail))
	case http.StatusNotFound:
		if method == http.MethodPost && strings.Contains(strings.ToLower(detail), "model") {
			return nil, resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefModelNotFound, detail))
		}
		return nil, resilience.Permanent(fmt.Errorf("%w: %s has nothing at %s (is the API address right, /v1 included?)", entity.ErrBriefProviderUnavailable, m.host(), req.URL.Path))
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		wait, told := retryAfter(resp.Header)
		retry := &entity.BriefRetryError{Detail: detail}
		if told {
			retry.RetryAt = time.Now().Add(wait)
		}
		if told && wait <= maxRetryWait {
			return nil, resilience.RetryAfter(retry, wait)
		}
		if idempotent {
			return nil, retry
		}
		return nil, resilience.Permanent(retry)
	}
	wrapped := fmt.Errorf("%w: %s (status %d)", entity.ErrBriefProviderUnavailable, detail, resp.StatusCode)
	if idempotent && resp.StatusCode >= 500 {
		return nil, wrapped
	}
	return nil, resilience.Permanent(wrapped)
}

// errorDetail is the provider's message, or the status when the body is not an API error.
func errorDetail(body []byte, status int) string {
	var e apiError
	if json.Unmarshal(body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return http.StatusText(status)
}

// noCredits reports whether the provider will not answer until someone pays or raises a limit.
// OpenAI says so with a 429, like a rate limit, told apart by its code; OpenCode with a 402.
func noCredits(body []byte, status int) bool {
	if status == http.StatusPaymentRequired {
		return true
	}
	var e apiError
	if status != http.StatusTooManyRequests || json.Unmarshal(body, &e) != nil {
		return false
	}
	switch e.Error.Code {
	case "credit_balance_exhausted", "insufficient_quota", "organization_spend_limit_exceeded",
		"project_spend_limit_exceeded", "api_key_spend_limit_exceeded", "organization_usage_limit_exceeded":
		return true
	}
	return e.Error.Type == "insufficient_quota"
}

// retryAfter reads Retry-After in seconds (false without one).
func retryAfter(h http.Header) (time.Duration, bool) {
	if secs, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After"))); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, true
	}
	return 0, false
}

func (m *Model) host() string {
	if u, err := url.Parse(m.base); err == nil && u.Host != "" {
		return u.Host
	}
	return "the provider"
}
