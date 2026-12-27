package mcp

import (
	"sort"

	"github.com/term-llm/term-llm/internal/llm/core"
)

// InspectCatalogueServers reports safe status text for policy-visible servers
// in the manager's current publication. visible identifies servers with at
// least one authorized, inspectable row. A nonempty catalogue never produces
// a status-only group when all its rows were filtered out.
func (m *Manager) InspectCatalogueServers(snapshot *CatalogueSnapshot, visible map[string]bool, includeStatusOnly bool) []core.CatalogueServer {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if snapshot == nil || snapshot != m.aggregate.Load() {
		return nil
	}

	var servers []core.CatalogueServer
	for name, state := range m.statuses {
		server, configured := m.configServer(name)
		if !configured || m.policyErrorFor(name, server) != nil {
			continue
		}
		catalogue := m.catalogues[name]
		if !visible[name] && (!includeStatusOnly || catalogue != nil && len(catalogue.Tools) > 0) {
			continue
		}
		status := inspectServerStatus(state, catalogue, visible[name])
		if status != "" {
			servers = append(servers, core.CatalogueServer{Name: name, Status: status})
		}
	}
	sort.Slice(servers, func(i, j int) bool { return servers[i].Name < servers[j].Name })
	return servers
}

func inspectServerStatus(state *ServerState, catalogue *ToolSnapshot, hasVisibleRows bool) string {
	switch state.Status {
	case StatusStarting:
		return "Starting"
	case StatusAuthRequired:
		return "Authentication required"
	case StatusFailed:
		return "Failed"
	case StatusReady:
		if catalogue != nil && state.RefreshError != nil {
			return "Refresh failed; using cached catalogue"
		}
		if catalogue != nil && len(catalogue.Tools) == 0 {
			return "Ready (empty catalogue)"
		}
		if hasVisibleRows {
			return "Ready"
		}
	}
	return ""
}

// InspectEntry returns a detached copy of an already cached definition. Check
// the cached server policy again without initiating a policy refresh or I/O.
func (m *Manager) InspectEntry(tool CatalogTool) (core.CatalogueEntry, bool) {
	if m.policyError(tool.Server) != nil {
		return core.CatalogueEntry{}, false
	}
	tool.Metadata = nil
	tool = cloneCatalogTool(tool)
	return core.CatalogueEntry{Spec: tool.ToolSpec(), Server: tool.Server, OriginalName: tool.OriginalName,
		Namespace: tool.Namespace, ChildName: tool.ChildName, EstimatedTokens: tool.EstimatedTokens,
		OutputSchema: tool.OutputSchema, Annotations: tool.Annotations, State: "unknown", Delivery: "unknown"}, true
}
