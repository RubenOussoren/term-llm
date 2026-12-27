package chat

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/tools"
	"github.com/term-llm/term-llm/internal/ui"
)

type chatInspectLegacyPlanner struct {
	core.ToolSurfacePlanner
}

func (chatInspectLegacyPlanner) ActiveToolSpecs(string) []core.ToolSpec {
	return []core.ToolSpec{{Name: "legacy_active"}}
}

type chatInspectPlanner struct {
	chatInspectLegacyPlanner
	entry string
	reads []string
}

func (p *chatInspectPlanner) InspectCatalogue(sessionID string) core.ToolCatalogue {
	p.reads = append(p.reads, sessionID)
	return core.ToolCatalogue{
		Basis: "last_plan",
		Entries: []core.CatalogueEntry{{
			Spec: core.ToolSpec{Name: p.entry}, Server: "issues", OriginalName: p.entry,
			State: "deferred", Delivery: "catalogue",
		}},
		Diagnostics: &core.ToolDiscoveryDiagnostics{
			ResolvedMode: "deferred", FallbackCount: 1, FallbackReason: "private provider error",
		},
	}
}

func TestChatInspectEmptySessionUsesActiveRunAndRefreshes(t *testing.T) {
	m := newTestChatModel(true)
	m.width, m.height = 120, 40
	m.sess = &session.Session{ID: "session-a"}
	must.NoErr(t, m.engine.RegisterTool(testutil.NewMockTool("idle_tool", "")))
	running := engine.NewEngine(m.provider, nil)
	must.NoErr(t, running.RegisterTool(testutil.NewMockTool("live_tool", "")))
	planner := &chatInspectPlanner{entry: "initial_tool"}
	running.SetToolSurfacePlanner(planner)
	m.mainRunManager = &MainRunManager{runs: map[string]*mainRunState{
		m.sess.ID: {active: true, engine: running},
	}}

	m.cmdInspect()
	if !m.inspectorMode || m.inspectorModel == nil {
		t.Fatal("/inspect did not open for an empty history")
	}
	view := func() string { return ui.StripANSI(m.inspectorModel.View().Content) }
	press := func(r rune) { m.inspectorModel.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) }
	if got := view(); !strings.Contains(got, "Conversation Inspector") || !strings.Contains(got, "t:tools · 2") {
		t.Fatalf("missing conversation title or tool count:\n%s", got)
	}

	press('t')
	if got := view(); !strings.Contains(got, "initial_tool") || !strings.Contains(got, "live_tool") || strings.Contains(got, "idle_tool") || strings.Contains(got, "legacy_active") {
		t.Fatalf("expected the active run's catalogue and registry only:\n%s", got)
	}
	press('i')
	if got := view(); !strings.Contains(got, "Native fallback") || strings.Contains(got, "private provider error") {
		t.Fatalf("expected sanitized discovery diagnostics:\n%s", got)
	}
	press('i')

	planner.entry = "refreshed_tool"
	press('R')
	if got := view(); !strings.Contains(got, "refreshed_tool") || strings.Contains(got, "initial_tool") {
		t.Fatalf("refresh did not replace the snapshot:\n%s", got)
	}
	m.sess = &session.Session{ID: "session-b"}
	press('R')
	if got := view(); strings.Contains(got, "refreshed_tool") || strings.Contains(got, "idle_tool") {
		t.Fatalf("refresh crossed the original session scope:\n%s", got)
	}
	if want := []string{"session-a", "session-a"}; !slices.Equal(planner.reads, want) {
		t.Fatalf("catalogue reads = %v, want %v", planner.reads, want)
	}
}

func TestChatInspectFiltersRegistryAndRetainsLegacyActiveSpecs(t *testing.T) {
	m := newTestChatModel(true)
	m.approvalMgr = tools.NewApprovalManager(tools.NewToolPermissions())
	m.approvalMgr.SetApprovalMode(tools.ModeYolo)
	m.engine.SetToolSurfacePlanner(chatInspectLegacyPlanner{})
	for _, name := range []string{"allowed_local", "denied_local", core.WebSearchToolName, tools.ManageWorkspaceToolName} {
		must.NoErr(t, m.engine.RegisterTool(testutil.NewMockTool(name, "")))
	}
	m.engine.SetAllowedToolsFilter([]string{"allowed_local", "legacy_active", core.WebSearchToolName, tools.ManageWorkspaceToolName})
	defs := m.inspectorDefinitions("session-a", m.engine)
	if defs.Basis != "local" || len(defs.Rows) != 2 {
		t.Fatalf("unexpected fallback: %+v", defs)
	}
	if got := defs.Rows; got[0].Name != "allowed_local" || got[1].Name != "legacy_active" || got[1].State != "" || got[1].Delivery != "" {
		t.Fatalf("unexpected filtered fallback rows: %+v", got)
	}
}
