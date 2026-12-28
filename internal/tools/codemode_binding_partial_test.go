package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestCodeModePartialAdmissionListsChildrenWithoutAdmittingSpawn(t *testing.T) {
	const parent = "control-only-parent"
	manager := newAgentBindingRegistry(t, SpawnAgentToolName)
	t.Cleanup(manager.ApprovalMgr.Close)
	store := newWatchToolStore(t, parent)
	manager.Registry.GetSpawnAgentTool().SetRunner(&persistentLifecycleRunner{
		lifecycleRunner: &lifecycleRunner{}, store: store,
	})
	ctx := core.ContextWithSessionID(context.Background(), parent)
	must.NoErr(t, store.PutAgentRun(ctx, session.AgentRun{
		ID: "prior-child", ParentSessionID: parent, AgentName: "developer", Status: "completed",
	}))

	// Only the control is admitted; its service must still be discovered without
	// giving this cell access to spawn_agent or any other control.
	authority := captureBindingAuthority(t, manager.Registry, parent, []string{ListAgentsToolName})
	defer authority.Close()
	for _, name := range []string{SpawnAgentToolName, CancelAgentToolName} {
		if _, ok := authority.Tool(name); ok {
			t.Errorf("list-only admission unexpectedly bound %s", name)
		}
	}
	out := lifecycleCall(t, bindingTool(t, authority, ListAgentsToolName), ctx, `{}`)
	if out.IsError {
		t.Fatalf("list-only call failed: %s", out.Content)
	}
	var rows []struct {
		ID string `json:"agent_id"`
	}
	must.NoErr(t, json.Unmarshal([]byte(out.Content), &rows))
	if len(rows) != 1 || rows[0].ID != "prior-child" {
		t.Fatalf("list-only call did not show the configured service's child: %s", out.Content)
	}
}

func TestCodeModePartialAdmissionSearchUsesActivationCatalogueAsFallback(t *testing.T) {
	manager := newAgentBindingRegistry(t, ReadFileToolName)
	t.Cleanup(manager.ApprovalMgr.Close)
	registry := manager.Registry
	registry.mu.Lock()
	registry.tools[SearchSkillsToolName] = NewSearchSkillsTool(nil)
	registry.mu.Unlock()
	names := []string{SearchSkillsToolName}
	ctx := context.Background()
	const query = `{"query":"fallback-catalogue"}`

	unavailable := captureBindingAuthority(t, registry, "no-catalogue", names)
	defer unavailable.Close()
	if out := lifecycleCall(t, bindingTool(t, unavailable, SearchSkillsToolName), ctx, query); !out.IsError || !strings.Contains(out.Content, "binding_unavailable") {
		t.Fatalf("search without either catalogue did not fail closed: %+v", out)
	}

	registry.RegisterSkillTool(toolTestSkillRegistry(t, map[string]string{
		"catalogue-probe": "---\nname: catalogue-probe\ndescription: fallback-catalogue workflow\n---\nBody\n",
	}))
	authority := captureBindingAuthority(t, registry, "with-catalogue", names)
	defer authority.Close()
	if out := lifecycleCall(t, bindingTool(t, authority, SearchSkillsToolName), ctx, query); out.IsError || !strings.Contains(out.Content, "**catalogue-probe**") {
		t.Fatalf("search did not find the skill in the activation catalogue: %+v", out)
	}
	if _, ok := authority.Tool(ActivateSkillToolName); ok {
		t.Fatal("search fallback implicitly admitted activate_skill")
	}
}
