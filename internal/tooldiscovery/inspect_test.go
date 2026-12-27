package tooldiscovery

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/config"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/mcp"
	"github.com/term-llm/term-llm/internal/testutil"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestInspectCatalogueStrategies(t *testing.T) {
	t.Parallel()
	const pinned = "federation__special_action"
	const loaded = "federation__realistic_operation_01"
	const other = "federation__realistic_operation_02"
	for _, tc := range []struct {
		name, mode, strategy      string
		provider                  core.Provider
		loadedState, delivery     string
		otherState, otherDelivery string
		portable, native          bool
	}{
		{name: "eager", mode: "eager", strategy: "portable", provider: mockprovider.NewMockProvider("eager"), loadedState: "pinned", delivery: "direct", otherState: "pinned", otherDelivery: "direct"},
		{name: "portable", mode: "deferred", strategy: "portable", provider: mockprovider.NewMockProvider("portable"), loadedState: "active", delivery: "direct", otherState: "deferred", otherDelivery: "catalogue", portable: true},
		{name: "native", mode: "deferred", strategy: "native", provider: &nativeScriptProvider{supported: true}, loadedState: "active", delivery: "discovery", otherState: "deferred", otherDelivery: "catalogue", native: true},
		{name: "client-deferred", mode: "deferred", strategy: "portable", provider: &deferringBridgeMockProvider{MockProvider: mockprovider.NewMockProvider("bridge")}, loadedState: "client_deferred", delivery: "client", otherState: "client_deferred", otherDelivery: "client"},
		{name: "fixed eager bridge", mode: "deferred", strategy: "portable", provider: &bridgeMockProvider{MockProvider: mockprovider.NewMockProvider("bridge")}, loadedState: "pinned", delivery: "direct", otherState: "pinned", otherDelivery: "direct"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			manager := inspectFixtureManager(t, map[string]mcp.ServerConfig{"federation": {AlwaysLoad: []string{"special_action"}}}, "federation")
			p, err := NewPlanner(config.ToolDiscoveryConfig{Mode: tc.mode, Strategy: tc.strategy}, manager, engine.NewEngine(tc.provider, nil))
			must.NoErr(t, err)
			assertInspectUnknown(t, p.InspectCatalogue("parent"), "no_plan", 25)

			req := beginInspectRun(t, p, tc.provider, "parent")
			if tc.portable || tc.native {
				args := json.RawMessage(`{"tool_names":["` + loaded + `"]}`)
				if tc.native {
					output, err := p.ResolveNativeToolDiscovery(t.Context(), "run", core.ToolDiscoveryCall{ID: "search", Arguments: args})
					must.NoErr(t, err)
					if len(output.Tools) != 1 || output.Tools[0].Spec.Name != loaded {
						t.Fatalf("native activation did not load fixture: %+v", output.Tools)
					}
				} else {
					tool := &SearchTool{planner: p}
					must.NoErr(t, must.ErrOf(tool.Execute(core.ContextWithToolRunID(t.Context(), "run"), args)))
				}
				must.NoErr(t, must.ErrOf(p.PrepareTurn(t.Context(), tc.provider, req, "run", 2, 6)))
			}
			p.EndRun("run")

			got := p.InspectCatalogue("parent")
			if got.Basis != "last_plan" || len(got.Entries) != 25 || got.NativeSearch != tc.native || (got.Search != nil) != tc.portable {
				t.Fatalf("projection basis=%q entries=%d portable=%t native=%t", got.Basis, len(got.Entries), got.Search != nil, got.NativeSearch)
			}
			if got.Search != nil && got.Search.Name != ToolSearchName {
				t.Fatalf("portable search spec = %q", got.Search.Name)
			}
			assertInspectEntry(t, got, pinned, "pinned", "direct")
			assertInspectEntry(t, got, loaded, tc.loadedState, tc.delivery)
			assertInspectEntry(t, got, other, tc.otherState, tc.otherDelivery)
			assertInspectIdentity(t, got, manager.CatalogueSnapshot())
			assertInspectTotals(t, got)
			assertInspectUnknown(t, p.InspectCatalogue("child"), "no_plan", 25)
		})
	}
}

func TestInspectCatalogueAuthorization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	configDir := filepath.Join(home, "term-llm")
	must.NoErr(t, os.MkdirAll(configDir, 0700))
	must.NoErr(t, os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte("mcp: {servers: {hidden: {agents: []}}}"), 0600))

	const allowed = "visible__special_action"
	const denied = "visible__realistic_operation_01"
	manager := inspectFixtureManager(t, map[string]mcp.ServerConfig{"visible": {}, "hidden": {}}, "visible")
	provider := mockprovider.NewMockProvider("authorization")
	eng := engine.NewEngine(provider, nil)
	p, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "eager"}, manager, eng)
	must.NoErr(t, err)
	beginInspectRun(t, p, provider, "chat")
	p.EndRun("run")
	assertInspectEntry(t, p.InspectCatalogue("chat"), denied, "pinned", "direct")

	eng.SetAllowedToolsFilter([]string{allowed})
	got := p.InspectCatalogue("chat")
	if len(got.Entries) != 1 || got.Entries[0].Spec.Name != allowed {
		t.Fatalf("restricted snapshot returned %d rows; want only %s", len(got.Entries), allowed)
	}
	for _, server := range got.Servers {
		if server.Name == "hidden" {
			t.Fatal("projection exposed a server denied by MCP policy")
		}
	}
	if got.Diagnostics != nil {
		d := got.Diagnostics
		if d.PinnedCount+d.ActiveMCPCount+d.DeferredCount > 1 {
			t.Fatalf("restricted snapshot leaked denied tool totals: %+v", d)
		}
		for _, server := range d.Servers {
			if server.Name == "hidden" || server.Total > 1 {
				t.Fatalf("restricted snapshot leaked denied server diagnostics: %+v", server)
			}
		}
	}
}

func TestInspectCatalogueStaleAfterCatalogueChange(t *testing.T) {
	t.Parallel()
	manager := inspectFixtureManager(t, map[string]mcp.ServerConfig{"alpha": {}, "beta": {}}, "alpha")
	provider := mockprovider.NewMockProvider("stale")
	p, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "eager"}, manager, engine.NewEngine(provider, nil))
	must.NoErr(t, err)
	beginInspectRun(t, p, provider, "chat")
	p.EndRun("run")
	assertInspectEntry(t, p.InspectCatalogue("chat"), "alpha__special_action", "pinned", "direct")
	ensureInspectServers(t, manager, "beta")

	got := p.InspectCatalogue("chat")
	assertInspectUnknown(t, got, "stale", 50)
	alpha := assertInspectEntry(t, got, "alpha__special_action", "unknown", "unknown")
	beta := assertInspectEntry(t, got, "beta__special_action", "unknown", "unknown")
	if alpha.OriginalName != "special_action" || beta.OriginalName != alpha.OriginalName || alpha.Server != "alpha" || beta.Server != "beta" {
		t.Fatalf("same original name did not retain both explicit server identities: %+v / %+v", alpha, beta)
	}
	if got.Diagnostics != nil && (got.Diagnostics.PinnedCount != 0 || got.Diagnostics.ActiveMCPCount != 0 || got.Diagnostics.DeferredCount != 0) {
		t.Fatalf("stale snapshot mixed previous membership totals with new rows: %+v", got.Diagnostics)
	}
}

func TestInspectCatalogueFailedServerStatusIsSafe(t *testing.T) {
	t.Parallel()
	const secret = "secret-in-command-name"
	manager := inspectFixtureManager(t, map[string]mcp.ServerConfig{
		"broken": {Command: filepath.Join(t.TempDir(), secret)},
	})
	if failures := manager.Ensure(t.Context(), []string{"broken"}); failures["broken"] == "" {
		t.Fatal("expected fixture startup failure")
	}
	provider := mockprovider.NewMockProvider("failed server")
	p, err := NewPlanner(config.ToolDiscoveryConfig{}, manager, engine.NewEngine(provider, nil))
	must.NoErr(t, err)
	got := p.InspectCatalogue("chat")
	if len(got.Entries) != 0 || len(got.Servers) != 1 || got.Servers[0].Name != "broken" {
		t.Fatalf("failed authorized server should remain visible without tools: %+v", got)
	}
	if status := got.Servers[0].Status; status == "" || strings.Contains(status, secret) {
		t.Fatalf("failed server should have a sanitized status, got %q", status)
	}
}

func TestInspectCatalogueDoesNotStartLazyManager(t *testing.T) {
	t.Parallel()
	manager := mcp.NewLazyManager(func(*mcp.Manager) error { t.Fatal("inspection loaded lazy MCP config"); return nil })
	provider := mockprovider.NewMockProvider("lazy")
	eng := engine.NewEngine(provider, nil)
	p, err := NewPlanner(config.ToolDiscoveryConfig{}, manager, eng)
	must.NoErr(t, err)
	before := captureInspectState(p)
	for range 2 {
		got := p.InspectCatalogue("missing")
		if len(got.Entries) != 0 || got.Search != nil || got.NativeSearch {
			t.Fatalf("unloaded manager fabricated definitions: %+v", got)
		}
	}
	if !reflect.DeepEqual(before, captureInspectState(p)) || len(manager.GetAllStates()) != 0 || len(provider.RecordedRequests()) != 0 {
		t.Fatal("inspection created session or runtime state")
	}
	if _, ok := eng.Tools().Get(ToolSearchName); ok {
		t.Fatal("inspection registered portable search")
	}
}

func TestInspectCatalogueRereadIsNonMutating(t *testing.T) {
	t.Parallel()
	manager := inspectFixtureManager(t, map[string]mcp.ServerConfig{"alpha": {}, "not-started": {}}, "alpha")
	provider := mockprovider.NewMockProvider("read only")
	p, err := NewPlanner(config.ToolDiscoveryConfig{Mode: "deferred", MaxActiveTools: 1}, manager, engine.NewEngine(provider, nil))
	must.NoErr(t, err)
	req := beginInspectRun(t, p, provider, "chat")
	const loaded = "alpha__special_action"
	search := &SearchTool{planner: p}
	ctx := core.ContextWithToolRunID(t.Context(), "run")
	must.NoErr(t, must.ErrOf(search.Execute(ctx, json.RawMessage(`{"tool_names":["alpha__realistic_operation_01"]}`))))
	must.NoErr(t, must.ErrOf(search.Execute(ctx, json.RawMessage(`{"tool_names":["`+loaded+`"]}`))))
	must.NoErr(t, must.ErrOf(p.PrepareTurn(t.Context(), provider, req, "run", 2, 6)))
	p.ToolExecuted("chat", "run", loaded)
	beforeState := captureInspectState(p)
	beforeCatalogue, err := json.Marshal(manager.CatalogueSnapshot())
	must.NoErr(t, err)
	beforeServers := manager.GetAllStates()

	got := p.InspectCatalogue("chat")
	entry := assertInspectEntry(t, got, loaded, "active", "direct")
	if entry.Reason == "" || strings.Contains(entry.Reason, "exact:") {
		t.Fatalf("want a safe reason category for the loaded tool, got %q", entry.Reason)
	}
	for _, event := range p.Diagnostics("chat").Recent {
		if event.Reason != "" && got.Diagnostics != nil {
			for _, projected := range got.Diagnostics.Recent {
				if strings.Contains(projected.Reason, event.Reason) {
					t.Fatalf("projection disclosed raw activation reason %q", projected.Reason)
				}
			}
		}
	}
	// Projection-owned schemas must not write through to later reads or the cached catalogue.
	entry.Spec.Schema["type"] = "mutated in caller"
	for _, id := range []string{"chat", "missing", "chat"} {
		p.InspectCatalogue(id)
	}
	if got := assertInspectEntry(t, p.InspectCatalogue("chat"), loaded, "active", "direct").Spec.Schema["type"]; got != "object" {
		t.Fatalf("reread schema has leaked a caller mutation: %v", got)
	}
	if !reflect.DeepEqual(beforeState, captureInspectState(p)) {
		t.Fatal("inspection changed planner session, reload, recency, eviction, or run state")
	}
	afterCatalogue, err := json.Marshal(manager.CatalogueSnapshot())
	must.NoErr(t, err)
	if string(beforeCatalogue) != string(afterCatalogue) || !reflect.DeepEqual(beforeServers, manager.GetAllStates()) || len(provider.RecordedRequests()) != 0 {
		t.Fatal("inspection changed the catalogue or servers, or contacted the model")
	}
}

func TestInspectCataloguePendingReload(t *testing.T) {
	t.Parallel()
	const loaded = "beta__special_action"
	records := &testutil.SessionRecords{}
	must.NoErr(t, records.SaveSessionRecord(t.Context(), "chat", loadedToolsRecord, []byte(`["`+loaded+`"]`)))
	process := startDiscoveryProcess(t, records, 0, mockprovider.NewMockProvider("reload"), "alpha")
	process.run("chat")
	// The cache is now ready, but no new turn has consumed the reload queue.
	process.connect("beta")
	before := captureInspectState(process.Planner)
	saves := records.Saves()
	got := process.InspectCatalogue("chat")
	assertInspectEntry(t, got, loaded, "pending_reload", "unknown")
	if !reflect.DeepEqual(before, captureInspectState(process.Planner)) || records.Saves() != saves {
		t.Fatal("inspection consumed the pending reload")
	}
	process.run("chat")
	assertInspectEntry(t, process.InspectCatalogue("chat"), loaded, "active", "direct")
}

func inspectFixtureManager(t *testing.T, servers map[string]mcp.ServerConfig, start ...string) *mcp.Manager {
	t.Helper()
	for name, server := range servers {
		if server.Command == "" {
			server.Command = os.Args[0]
			server.Env = map[string]string{discoveryTestServerEnv: "1"}
			servers[name] = server
		}
	}
	manager := mcp.NewManagerWithConfig(&mcp.Config{Servers: servers})
	t.Cleanup(manager.StopAll)
	ensureInspectServers(t, manager, start...)
	return manager
}

func ensureInspectServers(t *testing.T, manager *mcp.Manager, names ...string) {
	t.Helper()
	if failures := manager.Ensure(t.Context(), names); len(failures) > 0 {
		t.Fatalf("MCP fixture startup failed: %v", failures)
	}
}

func beginInspectRun(t *testing.T, p *Planner, provider core.Provider, session string) *core.Request {
	t.Helper()
	req := &core.Request{SessionID: session, MaxTurns: 6}
	must.NoErr(t, must.ErrOf(p.BeginRun(t.Context(), provider, req, "run")))
	must.NoErr(t, must.ErrOf(p.PrepareTurn(t.Context(), provider, req, "run", 1, 6)))
	return req
}

func assertInspectEntry(t *testing.T, cat core.ToolCatalogue, name, state, delivery string) core.CatalogueEntry {
	t.Helper()
	for _, row := range cat.Entries {
		if row.Spec.Name == name {
			if row.State != state || row.Delivery != delivery {
				t.Fatalf("%s: got %s / %s, want %s / %s", name, row.State, row.Delivery, state, delivery)
			}
			return row
		}
	}
	t.Fatalf("row %q missing (%s, %d rows)", name, cat.Basis, len(cat.Entries))
	return core.CatalogueEntry{}
}

func assertInspectUnknown(t *testing.T, cat core.ToolCatalogue, basis string, count int) {
	t.Helper()
	if cat.Basis != basis || len(cat.Entries) != count || cat.Search != nil || cat.NativeSearch {
		t.Fatalf("got basis=%q, %d rows, portable=%t native=%t; want %q, %d rows, no search evidence", cat.Basis, len(cat.Entries), cat.Search != nil, cat.NativeSearch, basis, count)
	}
	for _, row := range cat.Entries {
		if row.State != "unknown" || row.Delivery != "unknown" {
			t.Fatalf("%s gave %s unsupported membership %s / %s", basis, row.Spec.Name, row.State, row.Delivery)
		}
	}
}

func assertInspectIdentity(t *testing.T, cat core.ToolCatalogue, snapshot *mcp.CatalogueSnapshot) {
	t.Helper()
	byName := make(map[string]mcp.CatalogTool, len(snapshot.Tools))
	for _, tool := range snapshot.Tools {
		byName[tool.Name] = tool
	}
	for _, row := range cat.Entries {
		tool, ok := byName[row.Spec.Name]
		if !ok || row.Server != tool.Server || row.OriginalName != tool.OriginalName || row.Namespace != tool.Namespace || row.ChildName != tool.ChildName || !reflect.DeepEqual(row.Spec.Schema, tool.InputSchema) {
			t.Fatalf("projection lost catalogue identity or schema for %q: %+v", row.Spec.Name, row)
		}
		delete(byName, row.Spec.Name)
	}
	if len(byName) != 0 {
		t.Fatalf("projection omitted %d catalogue tools", len(byName))
	}
}

func assertInspectTotals(t *testing.T, cat core.ToolCatalogue) {
	t.Helper()
	var pinned, active, deferred int
	for _, row := range cat.Entries {
		switch row.State {
		case "pinned":
			pinned++
		case "active":
			active++
		case "deferred", "client_deferred":
			deferred++
		}
	}
	if d := cat.Diagnostics; d == nil || d.PinnedCount != pinned || d.ActiveMCPCount != active || d.DeferredCount != deferred {
		t.Fatalf("diagnostics disagree with pinned/active/deferred rows %d/%d/%d: %+v", pinned, active, deferred, d)
	}
}

type inspectStateSnapshot struct {
	clock      uint64
	sessions   map[string]sessionState
	runs       map[string]string
	strategies map[string]Strategy
	search     map[string]bool
	fallback   map[string]bool
}

func captureInspectState(p *Planner) inspectStateSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := inspectStateSnapshot{p.stateClock, make(map[string]sessionState, len(p.sessions)), maps.Clone(p.runs), maps.Clone(p.runStrategies), maps.Clone(p.searchAllowed), maps.Clone(p.fallbackUsed)}
	for key, state := range p.sessions {
		copy := *state
		copy.active = maps.Clone(state.active)
		copy.sent = maps.Clone(state.sent)
		copy.evicted = maps.Clone(state.evicted)
		copy.reload = slices.Clone(state.reload)
		copy.recent = slices.Clone(state.recent)
		copy.recentEvictions = slices.Clone(state.recentEvictions)
		copy.lastDiagnostics.Servers = slices.Clone(state.lastDiagnostics.Servers)
		copy.lastDiagnostics.Recent = slices.Clone(state.lastDiagnostics.Recent)
		copy.lastDiagnostics.RecentEvictions = slices.Clone(state.lastDiagnostics.RecentEvictions)
		out.sessions[key] = copy
	}
	return out
}
