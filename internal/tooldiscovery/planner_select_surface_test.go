package tooldiscovery

import (
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestSurfaceReleasesTemporaryPins(t *testing.T) {
	t.Parallel()
	manager := startDiscoveryTestManager(t)
	provider := mockprovider.NewMockProvider("surface pins")
	eng := engine.NewEngine(provider, nil)
	planner, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "deferred", Strategy: "portable"}, manager, eng)
	must.NoErr(t, err)

	const session, run = "surface-pins", "surface-pins-run"
	const discovered, forced = "federation__realistic_operation_00", "federation__special_action"
	req := core.Request{SessionID: session}
	must.NoErr(t, must.ErrOf(planner.BeginRun(t.Context(), provider, &req, run)))
	t.Cleanup(func() { planner.EndRun(run) })
	_, _, _, _, _, _, err = planner.activate(run, searchInput{ToolNames: []string{discovered}})
	must.NoErr(t, err)

	req.LastTurnToolChoice = &core.ToolChoice{Mode: core.ToolChoiceName, Name: discovered}
	reset, err := planner.PrepareTurn(t.Context(), provider, &req, run, 0, 5)
	must.NoErr(t, err)
	if d := planner.Diagnostics(session); reset != "" || d.PinnedCount != 1 || d.DynamicActive != 0 {
		t.Fatalf("last-turn choice did not pin the discovered tool: reset = %q, diagnostics = %+v", reset, d)
	}

	req.ToolChoice = core.ToolChoice{Mode: core.ToolChoiceName, Name: forced}
	reset, err = planner.PrepareTurn(t.Context(), provider, &req, run, 1, 5)
	must.NoErr(t, err)
	if d := planner.Diagnostics(session); reset != "" || d.PinnedCount != 1 || d.DynamicActive != 1 || !hasTool(req.Tools, forced) {
		t.Fatalf("current choice did not replace the pin and retain discovery: reset = %q, tools = %v, diagnostics = %+v", reset, toolNames(req.Tools), d)
	}

	req.ToolChoice, req.LastTurnToolChoice = core.ToolChoice{}, nil
	reset, err = planner.PrepareTurn(t.Context(), provider, &req, run, 1, 5)
	must.NoErr(t, err)
	if reset != "an MCP tool is no longer pinned" || hasTool(req.Tools, forced) || !hasTool(req.Tools, discovered) {
		t.Fatalf("releasing forced-only pin: reset = %q, tools = %v", reset, toolNames(req.Tools))
	}
	reset, err = planner.PrepareTurn(t.Context(), provider, &req, run, 1, 5)
	must.NoErr(t, err)
	if reset != "" {
		t.Fatalf("unchanged surface repeated the reset: %q", reset)
	}
}
