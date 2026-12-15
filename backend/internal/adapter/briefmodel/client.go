// Package briefmodel holds what the "Brief me" provider adapters share; each provider is a
// package of its own under it (ADR-0018).
package briefmodel

import (
	"net/http"
	"time"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// ProbeTimeout bounds one probe request: a small read, unlike a brief.
const ProbeTimeout = 30 * time.Second

// Client is a copy of base (a client bounded by entity.BriefCallTimeout when nil) that never follows a redirect: a 307 would
// carry the prompt, and a key sent in a custom header, to a host the operator did not choose
// (ADR-0018). The redirect itself comes back as the answer, which an adapter reports as a failure.
func Client(base *http.Client) *http.Client {
	client := http.Client{Timeout: entity.BriefCallTimeout}
	if base != nil {
		client = *base
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}
