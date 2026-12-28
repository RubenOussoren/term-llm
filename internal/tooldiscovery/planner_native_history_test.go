package tooldiscovery

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/mcp"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestNativeHistoryLateOrphanDiscardsReplay(t *testing.T) {
	t.Parallel()
	manager := startDiscoveryTestManagerWith(t, mcp.ServerConfig{AlwaysLoad: []string{"special_action"}})
	provider := &nativeScriptProvider{supported: true}
	planner, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "deferred", Strategy: "native"}, manager, engine.NewEngine(provider, nil))
	must.NoErr(t, err)

	const pinned = "federation__special_action"
	const loaded = "federation__realistic_operation_00"
	const fresh = "federation__realistic_operation_01"
	snapshot := manager.CatalogueSnapshot()
	call := func(id string) core.Part {
		return core.Part{Type: core.PartDiscoveryCall, DiscoveryCall: &core.ToolDiscoveryCall{ID: id}}
	}
	output := func(id, name string) core.Part {
		t.Helper()
		for _, tool := range snapshot.Tools {
			if tool.Name == name {
				return core.Part{Type: core.PartDiscoveryOutput, DiscoveryOutput: &core.ToolDiscoveryOutput{
					CallID: id, Tools: []core.DiscoveredTool{{Spec: tool.ToolSpec(), SchemaHash: tool.SchemaHash}},
				}}
			}
		}
		t.Fatalf("missing fixture tool %q", name)
		return core.Part{}
	}

	seed := core.Request{SessionID: "orphaned-replay", Messages: []core.Message{{
		Role: core.RoleAssistant, Parts: []core.Part{call("seed"), output("seed", loaded)},
	}}}
	reset, err := planner.BeginRun(t.Context(), provider, &seed, "seed-run")
	must.NoErr(t, err)
	planner.EndRun("seed-run")
	if got := toolNames(planner.ActiveToolSpecs(seed.SessionID)); reset != "" || !slices.Equal(got, []string{loaded, pinned}) {
		t.Fatalf("seeding replay: reset = %q, active tools = %v", reset, got)
	}

	want := []core.Message{
		core.AssistantText("I found another capability."),
		core.AssistantText("Here is the update."),
		core.UserText("Continue."),
	}
	replay := core.Request{SessionID: seed.SessionID, Messages: []core.Message{
		{Role: core.RoleAssistant, Parts: []core.Part{want[0].Parts[0], call("valid"), output("valid", fresh)}},
		{Role: core.RoleAssistant, Parts: []core.Part{output("missing-call", loaded), want[1].Parts[0]}},
		want[2],
	}}
	reset, err = planner.BeginRun(t.Context(), provider, &replay, "orphan-run")
	must.NoErr(t, err)
	defer planner.EndRun("orphan-run")
	if !strings.Contains(reset, "missing its call replay item") {
		t.Fatalf("reset = %q, want missing-call reason", reset)
	}
	if !reflect.DeepEqual(replay.Messages, want) {
		t.Fatalf("replay = %#v, want only the original text in order: %#v", replay.Messages, want)
	}
	if got := toolNames(planner.ActiveToolSpecs(seed.SessionID)); !slices.Equal(got, []string{pinned}) {
		t.Fatalf("active tools = %v, want only the always-loaded pin %q", got, pinned)
	}
}
