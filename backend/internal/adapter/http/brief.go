package httpadapter

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
	"github.com/murilo/pr-follower/backend/internal/usecase/brief"
)

// briefUC answers 503 (code "unavailable") when the server runs without the brief use case (no
// GitHub sign-in). Briefs switched off by the operator are not this: the use case says so.
func (h *Handler) briefUC(w http.ResponseWriter) *brief.UseCase {
	if h.deps.BriefUC == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "ai briefs are not available", "code": "unavailable"})
	}
	return h.deps.BriefUC
}

// briefStatusJSON is the provider status the panel shows: never the key, nor the full base URL.
type briefStatusJSON struct {
	State     entity.BriefState `json:"state"`
	Provider  string            `json:"provider"`
	Model     string            `json:"model"`
	Host      string            `json:"host"`
	CheckedAt *string           `json:"checked_at"`
	Problems  []string          `json:"problems"`
}

// GetBriefStatus serves GET /api/v1/brief/status: which provider and model briefs use and whether
// they can be made now (docs/implementation-plan.md §8).
func (h *Handler) GetBriefStatus(w http.ResponseWriter, r *http.Request) {
	uc := h.briefUC(w)
	if uc == nil {
		return
	}
	st, err := uc.Status(r.Context())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	out := briefStatusJSON{State: st.State, Provider: st.Provider, Model: st.Model, Host: st.Host, Problems: st.Problems}
	if out.Problems == nil {
		out.Problems = []string{}
	}
	if !st.CheckedAt.IsZero() {
		at := st.CheckedAt.UTC().Format("2006-01-02T15:04:05Z07:00")
		out.CheckedAt = &at
	}
	writeJSON(w, http.StatusOK, out)
}

// GetBrief serves the reader's brief of a PR of a followed repository (?locale=pt-BR|en-US).
func (h *Handler) GetBrief(w http.ResponseWriter, r *http.Request) {
	uc := h.briefUC(w)
	if uc == nil {
		return
	}
	number, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || number <= 0 {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}
	fullName := chi.URLParam(r, "owner") + "/" + chi.URLParam(r, "name")
	view, err := uc.Get(r.Context(), *currentUser(r), fullName, number, r.URL.Query().Get("locale"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// GenerateBrief makes the reader's brief (body {"locale": "...", "replace": bool}). Cancellable
// with X-Operation-ID from any replica (ADR-0007).
func (h *Handler) GenerateBrief(w http.ResponseWriter, r *http.Request) {
	uc := h.briefUC(w)
	if uc == nil {
		return
	}
	number, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || number <= 0 {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}
	var body struct {
		Locale  string `json:"locale"`
		Replace bool   `json:"replace"`
	}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, 4096)); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			writeDomainError(w, entity.ErrInvalidInput)
			return
		}
	}
	ctx, release := h.beginOperation(r)
	defer release()
	fullName := chi.URLParam(r, "owner") + "/" + chi.URLParam(r, "name")
	view, err := uc.Generate(ctx, *currentUser(r), fullName, number, body.Locale, body.Replace)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// GetBriefOptout serves a repository's "Resumos por IA" switch.
func (h *Handler) GetBriefOptout(w http.ResponseWriter, r *http.Request) {
	uc := h.briefUC(w)
	if uc == nil {
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}
	setting, err := uc.RepositorySetting(r.Context(), currentUserID(r), id)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, setting)
}

// DisableBriefs (PUT) and EnableBriefs (DELETE) set the switch idempotently (ADR-0011).
func (h *Handler) DisableBriefs(w http.ResponseWriter, r *http.Request) { h.setBriefs(w, r, false) }
func (h *Handler) EnableBriefs(w http.ResponseWriter, r *http.Request)  { h.setBriefs(w, r, true) }

func (h *Handler) setBriefs(w http.ResponseWriter, r *http.Request, enabled bool) {
	uc := h.briefUC(w)
	if uc == nil {
		return
	}
	id, err := strconv.ParseUint(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}
	if err := uc.SetRepositoryEnabled(r.Context(), currentUserID(r), id, enabled); err != nil {
		writeDomainError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
