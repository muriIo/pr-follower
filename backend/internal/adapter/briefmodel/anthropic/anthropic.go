// Package anthropic is the "Brief me" provider adapter for Anthropic's Messages API (ADR-0018):
// briefs go only here, with the operator's key, model and optional gateway (BRIEF_BASE_URL).
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// DefaultHost and DefaultBaseURL are Anthropic's API; BRIEF_BASE_URL replaces it (a gateway
// serving /v1/...).
const (
	DefaultHost    = "api.anthropic.com"
	DefaultBaseURL = "https://" + DefaultHost
)

// maxRetryWait is the longest Retry-After waited for inside a request; a longer one is reported
// with its time so the reader can come back.
const maxRetryWait = 10 * time.Second

// Config is the operator's setting. APIKey is a secret: it is sent only to BaseURL and never logged.
type Config struct {
	APIKey     string
	Model      string
	BaseURL    string
	HTTPClient *http.Client
	Backoff    resilience.BackoffConfig
}

// Model is the port.BriefModel for Anthropic.
type Model struct {
	client sdk.Client
	model  string
	cfg    Config
}

var _ port.BriefModel = (*Model)(nil)

// New builds the adapter. The SDK's own retries are off (ADR-0006: resilience retries here), and
// nothing is read from ANTHROPIC_* environment variables: only the operator's BRIEF_* settings apply.
func New(cfg Config) *Model {
	base := cfg.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	opts := []option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(cfg.APIKey),
		option.WithBaseURL(strings.TrimRight(base, "/") + "/"),
		option.WithMaxRetries(0),
		option.WithRequestTimeout(entity.BriefCallTimeout),
		option.WithHTTPClient(briefmodel.Client(cfg.HTTPClient)),
	}
	return &Model{client: sdk.NewClient(opts...), model: cfg.Model, cfg: cfg}
}

// Probe reads the configured model (GET /v1/models/{model}): it spends no tokens and proves the API
// answers, the key is accepted and the model is served. A GET, so it is retried (ADR-0006).
func (m *Model) Probe(ctx context.Context) error {
	_, err := resilience.Retry(ctx, m.cfg.Backoff, func(reqCtx context.Context) (struct{}, error) {
		_, err := m.client.Models.Get(reqCtx, m.model, sdk.ModelGetParams{}, option.WithRequestTimeout(briefmodel.ProbeTimeout))
		if err != nil {
			return struct{}{}, m.classify(reqCtx, err, true)
		}
		return struct{}{}, nil
	})
	return err
}

// Brief sends the prompt with no tools: the model can only answer text. A POST that costs money,
// so it is repeated only when the provider said it was not processed (a rate limit or an overload
// with Retry-After, ADR-0011).
func (m *Model) Brief(ctx context.Context, prompt entity.BriefPrompt) (entity.BriefText, error) {
	if err := ctx.Err(); err != nil {
		return entity.BriefText{}, context.Cause(ctx)
	}
	params := sdk.MessageNewParams{
		Model:     sdk.Model(m.model),
		MaxTokens: int64(prompt.MaxOutputTokens + briefmodel.ThinkingTokens),
		System:    []sdk.TextBlockParam{{Text: prompt.System}},
		Messages:  []sdk.MessageParam{sdk.NewUserMessage(sdk.NewTextBlock(prompt.User))},
	}
	msg, err := resilience.RetryNonIdempotent(ctx, m.cfg.Backoff, func(reqCtx context.Context) (*sdk.Message, error) {
		msg, err := m.client.Messages.New(reqCtx, params)
		if err != nil {
			return nil, m.classify(reqCtx, err, false)
		}
		return msg, nil
	})
	if err != nil {
		return entity.BriefText{}, err
	}
	if m.cfg.BaseURL != "" { // the operator's own server or gateway
		read := msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens
		if err := briefmodel.CheckPromptRead(prompt, read); err != nil {
			return entity.BriefText{}, err
		}
	}
	if msg.StopReason == sdk.StopReasonRefusal {
		return entity.BriefText{}, fmt.Errorf("%w: the model declined to write this brief", entity.ErrBriefProviderUnavailable)
	}
	if msg.StopReason == sdk.StopReasonMaxTokens {
		return entity.BriefText{}, fmt.Errorf("%w: the model reached its output limit before finishing the brief", entity.ErrBriefProviderUnavailable)
	}
	var text strings.Builder
	for _, block := range msg.Content {
		if b, ok := block.AsAny().(sdk.TextBlock); ok {
			text.WriteString(b.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return entity.BriefText{}, fmt.Errorf("%w: the model answered no text", entity.ErrBriefProviderUnavailable)
	}
	return entity.BriefText{Text: text.String()}, nil
}

// classify maps an SDK error to an entity.ErrBrief* kind (ADR-0013 carried to the provider by
// ADR-0018), marked for resilience: retryable (idempotent), retry-after, or permanent.
func (m *Model) classify(ctx context.Context, err error, idempotent bool) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return resilience.Permanent(context.Cause(ctx))
	}
	var apiErr *sdk.Error
	if !errors.As(err, &apiErr) {
		// No answer at all (DNS, refused connection, timeout).
		wrapped := fmt.Errorf("%w: %s did not answer", entity.ErrBriefProviderUnavailable, m.host())
		if idempotent {
			return wrapped
		}
		return resilience.Permanent(wrapped)
	}
	detail := briefmodel.Detail(apiErr.Message, m.cfg.APIKey)
	if noCredits(apiErr) {
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefNoCredits, detail))
	}
	switch apiErr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefKeyRefused, detail))
	case http.StatusNotFound:
		return resilience.Permanent(fmt.Errorf("%w: %s", entity.ErrBriefModelNotFound, detail))
	case http.StatusTooManyRequests, 529, http.StatusServiceUnavailable:
		wait, told := retryAfter(apiErr.Response)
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
	wrapped := fmt.Errorf("%w: %s (status %d)", entity.ErrBriefProviderUnavailable, detail, apiErr.StatusCode)
	if idempotent && apiErr.StatusCode >= 500 {
		return wrapped
	}
	return resilience.Permanent(wrapped)
}

// noCredits reports whether Anthropic will not answer until someone pays or raises a limit. An empty
// balance and a spend limit the customer set are 400s without an error code, told apart from a bad
// request only by their message (seen live 2026-12-15).
func noCredits(err *sdk.Error) bool {
	switch err.ErrorCode() {
	case sdk.ErrorCodeEnforcedSpendLimitReached, sdk.ErrorCodeContractSpendLimitReached:
		return true
	}
	if err.StatusCode == http.StatusPaymentRequired {
		return true
	}
	msg := strings.ToLower(err.Message)
	return err.StatusCode == http.StatusBadRequest &&
		(strings.Contains(msg, "credit balance is too low") || strings.Contains(msg, "api usage limits"))
}

// retryAfter reads Retry-After in seconds (false without one).
func retryAfter(resp *http.Response) (time.Duration, bool) {
	if resp != nil {
		if secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("retry-after"))); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second, true
		}
	}
	return 0, false
}

func (m *Model) host() string {
	base := m.cfg.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	base = strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
	host, _, _ := strings.Cut(base, "/")
	return host
}
