package serve

import (
	"context"
	"net/http"

	"github.com/term-llm/term-llm/internal/app/serve/sessionactivity"
	"github.com/term-llm/term-llm/internal/swarm"
)

func (s *serveServer) handleSessionActivity(w http.ResponseWriter, r *http.Request, id, suffix string) bool {
	return sessionactivity.Handler{
		Store: s.store, Active: s.projectSessionActive, Cells: s.codeCellSummaries,
		Jobs: s.jobsV2, JobsServer: s.cfg.jobsServer,
		Boards: func(sessionID string) *swarm.BoardHistory {
			if rt := s.peekStatsRuntime(sessionID); rt != nil {
				return rt.toolMgr.GetSpawnAgentTool().SwarmBoards()
			}
			return nil
		},
		Children: func(ctx context.Context, parentID string) ([]sessionactivity.ChildRunProjection, bool, error) {
			projection, err := s.projectSessionChildren(ctx, parentID)
			return projection.Items, projection.Truncated, err
		},
	}.Route(w, r, id, suffix)
}
