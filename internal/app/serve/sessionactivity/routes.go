package sessionactivity

import (
	"net/http"
	"strings"
)

// Route dispatches Activity reads after the host resolves the session ID.
func (s Handler) Route(w http.ResponseWriter, r *http.Request, sessionID, suffix string) bool {
	if suffix == "activity" {
		s.ServeSession(w, r, sessionID)
	} else if id, ok := strings.CutPrefix(suffix, "activity/runs/"); ok {
		s.ServeRun(w, r, sessionID, id)
	} else if id, ok := strings.CutPrefix(suffix, "activity/swarm-boards/"); ok {
		s.ServeBoard(w, r, sessionID, id)
	} else {
		return false
	}
	return true
}
