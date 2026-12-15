// Package opencode is the "Brief me" provider adapter for OpenCode's pay-as-you-go inference
// (ADR-0018): the Chat Completions adapter pointed at OpenCode, which serves its paid text models
// through that API, with a probe of its own because its model list answers any key.
package opencode

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/murilo/pr-follower/backend/internal/adapter/briefmodel/openai"
	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/domain/port"
	"github.com/murilo/pr-follower/backend/internal/infrastructure/resilience"
)

// DefaultHost is where briefs and the key go.
const DefaultHost = "opencode.ai"

const (
	inferencePath = "/inference/openai/v1"
	// credentialPath answers any valid key and refuses every other one.
	credentialPath = "/console/api/v2/me"
)

// reasoningTokens is room on top of the answer's limit: most models here think before they answer,
// and thinking counts against the same limit.
const reasoningTokens = 12_000

// Config is the operator's setting. APIKey is a secret: it is sent only to Origin and never logged.
type Config struct {
	APIKey string
	Model  string
	// Origin replaces https://opencode.ai in tests.
	Origin     string
	HTTPClient *http.Client
	Backoff    resilience.BackoffConfig
}

// Model is the port.BriefModel for OpenCode. Brief is the Chat Completions adapter's.
type Model struct {
	*openai.Model
	origin, name string
}

var _ port.BriefModel = (*Model)(nil)

// New builds the adapter.
func New(cfg Config) *Model {
	origin := cfg.Origin
	if origin == "" {
		origin = "https://" + DefaultHost
	}
	return &Model{
		Model: openai.New(openai.Config{
			APIKey: cfg.APIKey, Model: cfg.Model, BaseURL: origin + inferencePath,
			ReasoningTokens: reasoningTokens, HTTPClient: cfg.HTTPClient, Backoff: cfg.Backoff,
		}),
		origin: origin, name: cfg.Model,
	}
}

type listedModel struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Cost struct {
		Text *struct {
			Input  price `json:"input"`
			Output price `json:"output"`
		} `json:"text"`
	} `json:"cost"`
}

type price struct {
	Price *float64 `json:"price"`
}

// free: listed at no price. A missing price is not a free one.
func (l listedModel) free() bool {
	t := l.Cost.Text
	return t != nil && t.Input.Price != nil && t.Output.Price != nil && *t.Input.Price == 0 && *t.Output.Price == 0
}

// Probe reads the key's own record, then the models its workspace may use; neither spends tokens.
// The list alone proves nothing about the key: it answers 200 with a wrong one. A free model is
// turned down here: OpenCode answers 403 for those outside its own client, and several keep or
// train on what they are sent.
func (m *Model) Probe(ctx context.Context) error {
	if _, err := m.Get(ctx, m.origin+credentialPath); err != nil {
		return err
	}
	body, err := m.Get(ctx, m.origin+inferencePath+"/models")
	if err != nil {
		return err
	}
	var list struct {
		Data []listedModel `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return fmt.Errorf("%w: OpenCode did not answer with a model list", entity.ErrBriefProviderUnavailable)
	}
	for _, l := range list.Data {
		switch {
		case l.ID != m.name:
			continue
		case l.Type != "" && l.Type != "chat":
			return fmt.Errorf("%w: %q is an OpenCode %s model: choose a chat model", entity.ErrBriefModelNotFound, m.name, l.Type)
		case l.free():
			return fmt.Errorf("%w: %q is a free model, which OpenCode serves only to its own client: choose a paid one", entity.ErrBriefModelNotFound, m.name)
		}
		return nil
	}
	return fmt.Errorf("%w: OpenCode does not serve %q to this key's workspace", entity.ErrBriefModelNotFound, m.name)
}
