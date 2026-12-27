package sessionactivity

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/term-llm/term-llm/internal/linkeddevices"
	"github.com/term-llm/term-llm/internal/swarm"
)

func (s Handler) boardHistory(sessionID string) *swarm.BoardHistory {
	if s.Boards == nil {
		return nil
	}
	return s.Boards(sessionID)
}

// ServeBoard revalidates the session and reads only that session's board history.
func (s Handler) ServeBoard(w http.ResponseWriter, r *http.Request, sessionID, boardID string) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, device := linkeddevices.DeviceFromRequest(r); device {
		writeError(w, http.StatusForbidden, "permission_error", "swarm board activity is restricted on this device")
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	if !validActivityID(boardID) || s.Store == nil {
		writeError(w, http.StatusNotFound, "not_found_error", "swarm board not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if parent, err := s.Store.Get(ctx, sessionID); err != nil || parent == nil {
		writeError(w, http.StatusNotFound, "not_found_error", "session not found")
		return
	}
	if history := s.boardHistory(sessionID); history != nil {
		if detail, ok := history.Detail(sessionID, boardID); ok {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(detail)
			return
		}
	}
	writeError(w, http.StatusNotFound, "not_found_error", "swarm board not found")
}
