package httpadapter

import (
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/readiness"
)

// readinessUC answers 503 (code "unavailable") when the server runs without the readiness
// checklist, like the other optional features.
func (h *Handler) readinessUC(w http.ResponseWriter) *readiness.UseCase {
	if h.deps.ReadinessUC == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the readiness checklist is not available", "code": "unavailable"})
	}
	return h.deps.ReadinessUC
}

// readinessDismissalJSON says who dismissed an item and when.
type readinessDismissalJSON struct {
	ByLogin string `json:"by_login"`
	At      string `json:"at"`
}

// readinessItemJSON is one checklist row. The usecase's View carries no json tags on purpose:
// the wire shape is this adapter's contract with the SPA, not the use case's.
type readinessItemJSON struct {
	Key           string                  `json:"key"`
	State         string                  `json:"state"`
	EvidencePath  string                  `json:"evidence_path,omitempty"`
	SuggestedPath string                  `json:"suggested_path,omitempty"`
	Template      string                  `json:"template,omitempty"`
	DocsURL       string                  `json:"docs_url,omitempty"`
	Dismissal     *readinessDismissalJSON `json:"dismissal"`
}

// readinessJSON is a repository's checklist as the panel reads it.
type readinessJSON struct {
	RepositoryID        uint64              `json:"repository_id"`
	Status              string              `json:"status"`
	ErrorCode           string              `json:"error_code,omitempty"`
	Done                int                 `json:"done"`
	Applicable          int                 `json:"applicable"`
	Unknown             int                 `json:"unknown"`
	FinishedAt          string              `json:"finished_at,omitempty"`
	ProtectionCheckedAt string              `json:"protection_checked_at,omitempty"`
	Items               []readinessItemJSON `json:"items"`
}

// rfc3339 renders a time in UTC, or "" for the zero time so omitempty drops it.
func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func toReadinessJSON(repositoryID uint64, v readiness.View) readinessJSON {
	out := readinessJSON{
		RepositoryID: repositoryID, Status: string(v.Status), ErrorCode: v.ErrorCode,
		Done: v.Done, Applicable: v.Applicable, Unknown: v.Unknown,
		FinishedAt: rfc3339(v.FinishedAt), ProtectionCheckedAt: rfc3339(v.ProtectionCheckedAt),
		Items: make([]readinessItemJSON, 0, len(v.Items)),
	}
	for _, it := range v.Items {
		row := readinessItemJSON{
			Key: string(it.Key), State: string(it.State), EvidencePath: it.EvidencePath,
			SuggestedPath: it.SuggestedPath, Template: it.Template, DocsURL: it.DocsURL,
		}
		if it.Dismissal != nil {
			row.Dismissal = &readinessDismissalJSON{ByLogin: it.Dismissal.ByLogin, At: rfc3339(it.Dismissal.At)}
		}
		out.Items = append(out.Items, row)
	}
	return out
}

// GetReadiness serves a followed repository's checklist (GET /repositories/{id}/readiness). A
// user who does not follow the repository gets the same 404 as an unknown one.
func (h *Handler) GetReadiness(w http.ResponseWriter, r *http.Request) {
	uc := h.readinessUC(w)
	if uc == nil {
		return
	}
	id, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}
	view, err := uc.Readiness(r.Context(), currentUserID(r), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toReadinessJSON(id, view))
}

// DismissReadinessItem marks an item "não se aplica" for the repository
// (PUT /repositories/{id}/readiness/{item}/dismissal). It converges to "dismissed" (ADR-0011): a
// repeat changes and announces nothing, and both answer the fresh view, so the panel needs no
// second request. The item key is validated by the use case, after the follow check.
func (h *Handler) DismissReadinessItem(w http.ResponseWriter, r *http.Request) {
	h.changeDismissal(w, r, (*readiness.UseCase).Dismiss)
}

// RestoreReadinessItem undoes a dismissal (DELETE /repositories/{id}/readiness/{item}/dismissal),
// idempotent like the PUT.
func (h *Handler) RestoreReadinessItem(w http.ResponseWriter, r *http.Request) {
	h.changeDismissal(w, r, (*readiness.UseCase).Restore)
}

func (h *Handler) changeDismissal(w http.ResponseWriter, r *http.Request, change func(*readiness.UseCase, context.Context, uint64, uint64, entity.ReadinessItemKey) error) {
	uc := h.readinessUC(w)
	if uc == nil {
		return
	}
	id, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}
	ctx, userID := r.Context(), currentUserID(r)
	if err := change(uc, ctx, userID, id, entity.ReadinessItemKey(chi.URLParam(r, "item"))); err != nil {
		writeDomainError(w, err)
		return
	}
	view, err := uc.Readiness(ctx, userID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toReadinessJSON(id, view))
}

// CheckReadiness queues a new check of the repository, or joins the one already queued or running
// (POST /repositories/{id}/readiness/check). The check runs in the background, so it answers 202
// with the fresh view, whose status is pending or checking. The request's own context is
// the cancellation: the panel aborts the request to give up waiting (ADR-0007).
func (h *Handler) CheckReadiness(w http.ResponseWriter, r *http.Request) {
	uc := h.readinessUC(w)
	if uc == nil {
		return
	}
	id, err := parseUintParam(r, "id")
	if err != nil {
		writeDomainError(w, err)
		return
	}
	ctx, userID := r.Context(), currentUserID(r)
	if err := uc.RequestCheck(ctx, userID, id); err != nil {
		writeDomainError(w, err)
		return
	}
	view, err := uc.Readiness(ctx, userID, id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, toReadinessJSON(id, view))
}
