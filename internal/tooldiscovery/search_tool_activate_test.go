package tooldiscovery

import (
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestActivateExactBatchReservesRequestedSlots(t *testing.T) {
	t.Parallel()
	manager := startDiscoveryTestManager(t)
	provider := mockprovider.NewMockProvider("exact-batch")
	eng := engine.NewEngine(provider, nil)
	planner, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "deferred", MaxActiveTools: 3}, manager, eng)
	must.NoErr(t, err)
	const runID = "exact-batch-run"
	req := core.Request{SessionID: "exact-batch", MaxTurns: 5}
	must.NoErr(t, must.ErrOf(planner.BeginRun(t.Context(), provider, &req, runID)))
	defer planner.EndRun(runID)

	_, _, _, _, _, _, err = planner.activate(runID, searchInput{ToolNames: []string{
		"realistic_operation_00", "realistic_operation_01", "realistic_operation_02",
	}})
	must.NoErr(t, err)
	must.NoErr(t, must.ErrOf(planner.PrepareTurn(t.Context(), provider, &req, runID, 0, 5)))

	// The oldest tool is requested twice via different spellings. It must
	// reserve exactly one slot even though it comes after a new candidate.
	names := []string{
		"realistic_operation_04",
		"FEDERATION/realistic_operation_00",
		"federation__realistic_operation_00",
		"unknown_tool",
		"realistic_operation_03",
		"realistic_operation_05",
	}
	loaded, already, evicted, omitted, unavailable, label, err := planner.activate(runID, searchInput{ToolNames: names})
	must.NoErr(t, err)
	var loadedNames []string
	for _, tool := range loaded {
		loadedNames = append(loadedNames, tool.Name)
	}
	if want := []string{"federation__realistic_operation_04", "federation__realistic_operation_03"}; !slices.Equal(loadedNames, want) {
		t.Errorf("loaded = %v, want %v", loadedNames, want)
	}
	if want := []string{"federation__realistic_operation_00"}; !slices.Equal(already, want) {
		t.Errorf("already active = %v, want %v", already, want)
	}
	if want := []string{"federation__realistic_operation_01", "federation__realistic_operation_02"}; !slices.Equal(evicted, want) {
		t.Errorf("evicted = %v, want %v", evicted, want)
	}
	if omitted != 1 || !slices.Equal(unavailable, []string{"unknown_tool"}) || label != strings.Join(names, ", ") {
		t.Errorf("omitted = %d, unavailable = %v, label = %q", omitted, unavailable, label)
	}
	reset, err := planner.PrepareTurn(t.Context(), provider, &req, runID, 1, 5)
	must.NoErr(t, err)
	if !strings.Contains(reset, "LRU-evicted") {
		t.Errorf("evicting sent tools did not request a reset: %q", reset)
	}
}
