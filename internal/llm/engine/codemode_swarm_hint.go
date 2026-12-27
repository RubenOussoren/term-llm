package engine

import (
	"context"
	"slices"

	"github.com/term-llm/term-llm/internal/codemode"
	"github.com/term-llm/term-llm/internal/llm/core"
)

const (
	swarmHint      = "\nSwarm orchestration: When the user requests a swarm or many parallel agents, prefer swarm.run() over individual spawn_agent calls. Run `return swarm.help()` first. Supports rosters of up to 128 workers (see help for host concurrency), per-worker prompts, model overrides, concurrency limits, and shared coordination tools."
	swarmSpawnHint = "\nFor swarms or large batches of agents, prefer swarm.run() via spawn_script."
)

// Advertise on this provider turn only. The registry and discovery planner
// cache their own specs; neither should retain a hint after revocation.
func (e *Engine) addSwarmHint(ctx context.Context, req *core.Request) {
	if !codemode.Available() {
		return
	}
	// Only recommend cells when the whole lifecycle is usable this turn.
	for _, name := range []string{codemode.ExecToolName, codemode.WaitToolName, codemode.CancelToolName} {
		if !canCallToolNamed(*req, name) || !e.IsToolAllowed(name) {
			return
		}
		tool, _ := e.tools.Get(name)
		if core.ToolOriginOf(tool) != (core.ToolOrigin{Class: core.ToolOriginBuiltin, ID: name}) {
			return
		}
	}
	for _, name := range []string{swarmSpawnName, swarmWaitName} {
		tool, _ := e.tools.Get(name)
		if core.ToolOriginOf(tool) != (core.ToolOrigin{Class: core.ToolOriginBuiltin, ID: name}) || !e.codeModeExposure(name, tool).Allowed {
			return
		}
		if name == swarmSpawnName {
			native, ok := tool.(nativeSwarmTool)
			if !ok || native.SwarmLimit(ctx) <= 0 {
				return
			}
		}
	}
	req.Tools = slices.Clone(req.Tools)
	for i := range req.Tools {
		switch req.Tools[i].Name {
		case codemode.ExecToolName:
			req.Tools[i].Description += swarmHint
		case swarmSpawnName:
			req.Tools[i].Description += swarmSpawnHint
		}
	}
}
