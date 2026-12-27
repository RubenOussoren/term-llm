package tooldiscovery

import (
	"slices"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/mcp"
)

func inspectServers(p *Planner, snapshot *mcp.CatalogueSnapshot, entries []core.CatalogueEntry) []core.CatalogueServer {
	if p == nil || p.manager == nil {
		return nil
	}
	engine := p.currentEngine()
	if engine == nil {
		return nil
	}
	allowed, restricted := engine.AllowedToolsFilter()
	visible := make(map[string]bool)
	for _, entry := range entries {
		if _, ok := slices.BinarySearch(allowed, entry.Spec.Name); entry.Server != "" && (!restricted || ok) {
			visible[entry.Server] = true
		}
	}
	// Without an authorized row, a tool allowlist can't establish that it
	// permits any definition from a lifecycle-only or genuinely empty server.
	return p.manager.InspectCatalogueServers(snapshot, visible, !restricted)
}
