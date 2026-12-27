package tooldiscovery

import (
	"slices"
	"strings"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/mcp"
)

func (p *Planner) Diagnostics(sessionID string) core.ToolDiscoveryDiagnostics {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.sessions[p.stateKey(sessionID, "")]
	if state == nil {
		return core.ToolDiscoveryDiagnostics{ConfiguredMode: string(p.mode), ConfiguredStrategy: string(p.strategy), DynamicLimit: p.maxActiveTools}
	}
	diagnostics := state.lastDiagnostics
	diagnostics.Recent = append([]core.ToolActivationDiagnostic(nil), diagnostics.Recent...)
	diagnostics.RecentEvictions = append([]core.ToolEvictionDiagnostic(nil), diagnostics.RecentEvictions...)
	diagnostics.Servers = append([]core.ToolDiscoveryServerDiagnostic(nil), diagnostics.Servers...)
	return diagnostics
}

// Keep the last successful selection separate from live activation state. A
// search or policy change may occur before the next turn. One byte per tool
// records the reason, never the query, arguments, or a copy of the schema.
type planInspection struct {
	rows   []selectionKind // indexed only within the matching immutable catalogue generation
	search bool
}

type selectionKind byte

const (
	_ selectionKind = iota // no evidence for a previously unauthorized tool
	deferredSelection
	evictedSelection
	clientSelection
	pinnedSelection
	alwaysSelection
	forcedSelection
	explicitSelection
	eagerSelection
	loadedSelection
	searchedSelection
	namedSelection
)

func capturePlan(snapshot *mcp.CatalogueSnapshot, authorized map[string]mcp.CatalogTool, state *sessionState, selection toolSurfaceSelection, req *core.Request) planInspection {
	result := planInspection{rows: make([]selectionKind, len(snapshot.Tools)), search: req.NativeToolDiscovery != nil || hasTool(req.Tools, ToolSearchName)}
	var client map[string]bool
	if state.strategy == StrategyDelegated {
		client = make(map[string]bool)
		for _, spec := range selection.activeSpecs {
			if spec.DeferLoading {
				client[spec.Name] = true
			}
		}
	}
	for i, tool := range snapshot.Tools {
		if _, ok := authorized[tool.Name]; !ok {
			continue
		}
		active, loaded := state.active[tool.Name]
		switch {
		case client[tool.Name]:
			result.rows[i] = clientSelection
		case loaded:
			result.rows[i] = selectedBy(active)
		case state.evicted[tool.Name]:
			result.rows[i] = evictedSelection
		default:
			result.rows[i] = deferredSelection
		}
	}
	return result
}

func selectedBy(active activeToolState) selectionKind {
	if active.Pinned {
		switch active.ActivatedBy {
		case "always_load":
			return alwaysSelection
		case "forced":
			return forcedSelection
		case "explicit":
			return explicitSelection
		case "eager":
			return eagerSelection
		default:
			return pinnedSelection
		}
	}
	switch {
	case strings.HasPrefix(active.ActivatedBy, "search:"):
		return searchedSelection
	case strings.HasPrefix(active.ActivatedBy, "exact:"):
		return namedSelection
	default:
		return loadedSelection
	}
}

func (k selectionKind) describe(entry *core.CatalogueEntry, strategy string) {
	switch k {
	case deferredSelection, evictedSelection:
		entry.State, entry.Delivery = "deferred", "catalogue"
		if k == evictedSelection {
			entry.Reason = "Evicted from the working set"
		}
	case clientSelection:
		entry.State, entry.Delivery = "client_deferred", "client"
	case pinnedSelection, alwaysSelection, forcedSelection, explicitSelection, eagerSelection:
		entry.State, entry.Delivery = "pinned", "direct"
		switch k {
		case alwaysSelection:
			entry.Reason = "Pinned by always_load"
		case forcedSelection:
			entry.Reason = "Required by tool choice"
		case explicitSelection:
			entry.Reason = "Explicitly selected"
		case eagerSelection:
			entry.Reason = "Eager loading"
		}
	case searchedSelection, namedSelection, loadedSelection:
		entry.State, entry.Delivery = "active", "direct"
		if strategy == string(StrategyNative) {
			entry.Delivery = "discovery"
		}
		if k == searchedSelection {
			entry.Reason = "Loaded by tool search"
		} else if k == namedSelection {
			entry.Reason = "Loaded by explicit tool name"
		}
	}
}

// InspectCatalogue is observational. In particular, do not use stateLocked
// (which creates sessions and updates recency) or the planner's search path.
func (p *Planner) InspectCatalogue(sessionID string) core.ToolCatalogue {
	result := core.ToolCatalogue{Basis: "no_plan"}
	snapshot, engine := p.manager.CatalogueSnapshot(), p.currentEngine()
	if snapshot == nil || engine == nil {
		return result
	}
	p.mu.Lock()
	var plan planInspection
	var reload []string
	var d core.ToolDiscoveryDiagnostics
	if state := p.sessions[p.stateKey(sessionID, "")]; state != nil {
		plan, d, reload = state.inspection, state.lastDiagnostics, slices.Clone(state.reload)
	}
	p.mu.Unlock()
	if d.ResolvedMode != "" {
		result.Basis = "stale"
		if d.CatalogueGen == snapshot.Generation && d.CatalogueHash == snapshot.Hash && len(plan.rows) == len(snapshot.Tools) {
			result.Basis = "last_plan"
		}
	}
	authorized := p.authorizedCatalogueTools(engine, snapshot.Tools)
	for i, tool := range snapshot.Tools {
		if _, ok := authorized[tool.Name]; !ok {
			continue
		}
		entry, ok := p.manager.InspectEntry(tool)
		if !ok {
			delete(authorized, tool.Name)
			continue
		}
		if result.Basis == "last_plan" {
			plan.rows[i].describe(&entry, d.Strategy)
		}
		if slices.Contains(reload, tool.Name) {
			entry.State, entry.Delivery, entry.Reason = "pending_reload", "unknown", "Awaiting session reload"
		}
		result.Entries = append(result.Entries, entry)
	}
	result.Servers = inspectServers(p, snapshot, result.Entries)
	if snapshot != p.manager.CatalogueSnapshot() || engine != p.currentEngine() {
		return core.ToolCatalogue{Basis: "stale"}
	}
	if result.Basis == "last_plan" {
		result.Diagnostics = inspectDiagnostics(d, result.Entries, authorized)
		if plan.search && d.Strategy == string(StrategyNative) {
			result.NativeSearch = true
		}
		if plan.search && d.Strategy == string(StrategyPortable) && p.searchToolInstalled(engine) && result.Diagnostics.DeferredCount > 0 {
			spec := (&SearchTool{planner: p}).Spec()
			result.Search = &spec
		}
	}
	return result
}

// Recompute aggregates after current access checks, and never expose provider
// errors, raw queries or stale server identities in the legacy diagnostics.
func inspectDiagnostics(d core.ToolDiscoveryDiagnostics, entries []core.CatalogueEntry, authorized map[string]mcp.CatalogTool) *core.ToolDiscoveryDiagnostics {
	out := &core.ToolDiscoveryDiagnostics{ConfiguredMode: d.ConfiguredMode, ResolvedMode: d.ResolvedMode, ConfiguredStrategy: d.ConfiguredStrategy, Strategy: d.Strategy, DynamicLimit: d.DynamicLimit, FallbackCount: d.FallbackCount}
	if d.FallbackCount > 0 {
		out.FallbackReason = "Native discovery fell back to portable search"
	}
	servers := make(map[string]*core.ToolDiscoveryServerDiagnostic)
	for _, entry := range entries {
		server := servers[entry.Server]
		if server == nil {
			server = &core.ToolDiscoveryServerDiagnostic{Name: entry.Server, ResolvedMode: d.ResolvedMode}
			servers[entry.Server] = server
		}
		server.Total++
		switch entry.State {
		case "active":
			out.ActiveMCPCount++
			out.ActiveMCPTokens += entry.EstimatedTokens
			server.Active++
		case "pinned":
			out.PinnedCount++
			out.PinnedTokens += entry.EstimatedTokens
			server.Pinned++
		case "deferred", "client_deferred":
			out.DeferredCount++
			out.DeferredTokens += entry.EstimatedTokens
			server.Deferred++
		}
	}
	out.DynamicActive = out.ActiveMCPCount
	out.Servers = sortedServerDiagnostics(servers)
	for _, event := range d.Recent {
		if _, ok := authorized[event.Name]; !ok {
			continue
		}
		switch {
		case strings.HasPrefix(event.Reason, "search:"):
			event.Reason = "search"
		case strings.HasPrefix(event.Reason, "exact:"):
			event.Reason = "exact"
		default:
			event.Reason = ""
		}
		out.Recent = append(out.Recent, event)
	}
	for _, event := range d.RecentEvictions {
		if _, ok := authorized[event.Name]; !ok {
			continue
		}
		if event.Reason != "least recently used" && event.Reason != "never executed" {
			event.Reason = ""
		}
		out.RecentEvictions = append(out.RecentEvictions, event)
	}
	out.EvictionCount = len(out.RecentEvictions)
	return out
}
