package engine

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/term-llm/term-llm/internal/codemode"
	"github.com/term-llm/term-llm/internal/llm/core"
)

const (
	swarmSpawnName = "spawn_agent"
	swarmWaitName  = "wait_agent"
)

type nativeSwarmTool interface {
	core.Tool
	SwarmLimit(context.Context) int
	RunSwarm(context.Context, json.RawMessage, func(func() error)) (core.ToolOutput, error)
}

func (c *nestedCell) SwarmLimit(ctx context.Context) int {
	if tool := c.swarmSpawn(); tool != nil {
		return tool.SwarmLimit(ctx)
	}
	return 0
}

func (c *nestedCell) CallSwarm(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	return c.call(ctx, swarmSpawnName, args, true)
}

func (c *nestedCell) swarmSpawn() nativeSwarmTool {
	if !c.background || c.swarmBinding(swarmWaitName) == nil {
		return nil
	}
	tool, _ := c.swarmBinding(swarmSpawnName).(nativeSwarmTool)
	return tool
}

// The name and the live allowlist alone are not enough: clients and remote
// tools cannot supply the native child service or its recovery binding.
func (c *nestedCell) swarmBinding(name string) core.Tool {
	origin := core.ToolOrigin{Class: core.ToolOriginBuiltin, ID: name}
	tool := c.serverTools[name]
	if core.ToolOriginOf(tool) != origin {
		return nil
	}
	if c.authority != nil {
		bound, ok := c.authority.Tool(name)
		if !ok || core.ToolOriginOf(bound) != origin {
			return nil
		}
		tool = bound
	}
	return tool
}

func (c *nestedCell) swarmOverride(ctx context.Context) (core.Tool, error) {
	tool := c.swarmSpawn()
	if tool == nil || tool.SwarmLimit(ctx) <= 0 {
		return nil, &codemode.Error{Code: "permission_denied", Message: "swarm requires admitted native spawn_agent and wait_agent"}
	}
	if _, err := c.identity(ctx, swarmWaitName); err != nil {
		return nil, err
	}
	return nestedSwarmTool{Tool: tool, swarm: tool, cell: c}, nil
}

type nestedSwarmTool struct {
	core.Tool
	swarm nativeSwarmTool
	cell  *nestedCell
}

func (t nestedSwarmTool) Execute(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
	// A wait binding revoked while scheduling the native invocation can no
	// longer recover any result the receipt marks pending.
	if _, err := t.cell.identity(ctx, swarmWaitName); err != nil {
		return core.ToolOutput{}, &codemode.Error{Code: errorCode(err), Message: err.Error(), Outcome: "not_dispatched"}
	}
	return t.swarm.RunSwarm(ctx, args, t.cell.stageSwarm)
}

func projectSwarmResult(output core.ToolOutput) (json.RawMessage, error) {
	raw := output.Programmatic
	if output.ProgrammaticOversized || len(raw) > codemode.Limits.RawResult || !json.Valid(raw) {
		return nil, fmt.Errorf("invalid or oversized swarm receipt")
	}
	return raw, nil
}
