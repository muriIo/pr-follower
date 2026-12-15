package httpadapter

import (
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/murilo/pr-follower/backend/internal/domain/entity"
)

// ListBotFindings serves the drawer's review-bot findings for a PR of a followed repository, read
// from GitHub with the user's token. Switched off by the operator, it answers enabled: false.
func (h *Handler) ListBotFindings(w http.ResponseWriter, r *http.Request) {
	if h.deps.BotFindingsUC == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "findings": []entity.BotFinding{}})
		return
	}
	number, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || number <= 0 {
		writeDomainError(w, entity.ErrInvalidInput)
		return
	}
	ctx, release := h.beginOperation(r)
	defer release()

	fullName := chi.URLParam(r, "owner") + "/" + chi.URLParam(r, "name")
	result, err := h.deps.BotFindingsUC.List(ctx, *currentUser(r), fullName, number)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": true, "findings": result.Findings, "threads_total": result.ThreadsTotal, "truncated": result.Truncated,
	})
}
