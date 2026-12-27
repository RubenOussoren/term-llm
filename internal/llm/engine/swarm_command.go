package engine

import (
	"context"
	"fmt"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine/swarmcommand"
)

// Check admission before even a compaction helper can call a provider. The
// opt-in is consumed once; the run-local anchor survives retries and steering.
func (e *Engine) prepareSwarmAndCompactTurn(ctx context.Context, req *core.Request, compaction *runCompactionController, swarm *swarmcommand.Turn) error {
	if req.SwarmModel == "" {
		return compaction.beforeTurn()
	}
	if !swarm.Started() {
		limit, reason := e.swarmAvailability(ctx, *req)
		if reason != "" {
			return fmt.Errorf("/swarm %s No workers started.", reason)
		}
		swarm.Start(req.Messages, limit, req.SwarmModel)
	}
	if err := compaction.beforeTurn(); err != nil {
		return err
	}
	return swarm.Anchor(req.Messages)
}
