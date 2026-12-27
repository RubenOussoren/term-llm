package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/term-llm/term-llm/internal/codemode"
	"github.com/term-llm/term-llm/internal/llm/core"
)

const (
	swarmHint      = "\nSwarm orchestration: When the user requests a swarm or many parallel agents, prefer swarm.run() over individual spawn_agent calls. Run `return swarm.help()` first unless its output is already provided. Supports rosters of up to 128 workers (see help for host concurrency), per-worker prompts, model overrides, concurrency limits, and shared coordination tools."
	swarmSpawnHint = "\nFor swarms or large batches of agents, prefer swarm.run() via spawn_script."
)

// swarmAvailability checks the whole lifecycle, not just the launching tool.
// Script controls must be callable by the model; the native child tools must
// be exposed to the cell, even if they aren't directly visible to the model.
func (e *Engine) swarmAvailability(ctx context.Context, req core.Request) (limit int, reason string) {
	if !codemode.Available() {
		return 0, "needs code mode. Use a build with code mode enabled and resend the command."
	}
	if !e.provider.Capabilities().ToolCalls {
		return 0, "needs a model that supports tool calls. Switch models and resend the command."
	}
	for _, name := range []string{codemode.ExecToolName, codemode.WaitToolName, codemode.CancelToolName} {
		if !canCallToolNamed(req, name) || !e.IsToolAllowed(name) || e.nativeSwarmBinding(name) == nil {
			return 0, swarmNeedsTool(name)
		}
	}
	spawn := e.nativeSwarmBinding(swarmSpawnName)
	if !e.codeModeExposure(swarmSpawnName, spawn).Allowed {
		return 0, swarmNeedsTool(swarmSpawnName)
	}
	if !e.codeModeExposure(swarmWaitName, e.nativeSwarmBinding(swarmWaitName)).Allowed {
		return 0, swarmNeedsTool(swarmWaitName)
	}
	native, ok := spawn.(nativeSwarmTool)
	if !ok {
		return 0, swarmNeedsTool(swarmSpawnName)
	}
	if limit = native.SwarmLimit(ctx); limit <= 0 {
		return 0, "needs swarm capacity. Enable worker slots and resend the command."
	}
	return limit, ""
}

func (e *Engine) nativeSwarmBinding(name string) core.Tool {
	tool, _ := e.tools.Get(name)
	if core.ToolOriginOf(tool) != (core.ToolOrigin{Class: core.ToolOriginBuiltin, ID: name}) {
		return nil
	}
	return tool
}

func swarmNeedsTool(name string) string {
	return fmt.Sprintf("needs %s. Enable it and resend the command.", name)
}

// Advertise on this provider turn only. The registry and discovery planner
// cache their own specs; neither should retain a hint after revocation.
func (e *Engine) addSwarmHint(ctx context.Context, req *core.Request) {
	if limit, _ := e.swarmAvailability(ctx, *req); limit <= 0 {
		return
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
