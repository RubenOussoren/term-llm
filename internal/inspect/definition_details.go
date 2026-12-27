package inspect

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/terminaltext"
)

var definitionDetailStates = []string{"pinned", "active", "deferred", "client_deferred", "pending_reload", "unknown"}

type definitionStateTotals struct {
	count, tokens, estimated int
}

type definitionTotals struct {
	count   int
	byState map[string]definitionStateTotals
}

func (totals *definitionTotals) add(row Definition) {
	state := row.State
	if !slices.Contains(definitionDetailStates, state) {
		state = "unknown"
	}
	if totals.byState == nil {
		totals.byState = make(map[string]definitionStateTotals)
	}
	total := totals.byState[state]
	total.count++
	if row.EstimatedTokens > 0 {
		total.tokens += row.EstimatedTokens
		total.estimated++
	}
	totals.byState[state] = total
	totals.count++
}

func (totals definitionTotals) summary() string {
	parts := []string{plural(totals.count, "tool")}
	for _, state := range definitionDetailStates {
		if total := totals.byState[state]; total.count > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", total.count, strings.ToLower(StateLabel(state))))
		}
	}
	return strings.Join(parts, " · ")
}

// definitionDetails derives totals from the same authorized rows as the index.
// Planner aggregates can refer to tools that the current viewer cannot inspect.
func definitionDetails(catalogue *core.ToolCatalogue, rows []Definition) []StatRow {
	if catalogue == nil {
		return nil
	}
	var totals definitionTotals
	servers := make(map[string]*definitionTotals, len(catalogue.Servers))
	for _, server := range catalogue.Servers {
		if server.Name != "" {
			// The projection supplies authorized server groups even when empty.
			servers[server.Name] = &definitionTotals{}
		}
	}
	authorized := make(map[string]Definition)
	for _, row := range rows {
		if row.Source != "mcp" {
			continue
		}
		totals.add(row)
		if row.Server != "" {
			if servers[row.Server] == nil {
				servers[row.Server] = &definitionTotals{}
			}
			servers[row.Server].add(row)
		}
		if _, exists := authorized[row.Name]; exists {
			// A flat name alone cannot authorize an ambiguous historical event.
			authorized[row.Name] = Definition{}
		} else {
			authorized[row.Name] = row
		}
	}
	var details []StatRow
	if catalogue.Basis == "last_plan" && catalogue.Diagnostics != nil {
		details = definitionPlanDetails(catalogue.Diagnostics, totals.byState["active"].count)
	}
	details = append(details, StatRow{Label: "MCP tools", Value: totals.summary()})
	for _, server := range slices.Sorted(maps.Keys(servers)) {
		details = append(details, StatRow{Label: "Server: " + terminaltext.SanitizeSingleLine(server), Value: servers[server].summary()})
	}
	for _, state := range definitionDetailStates {
		if total := totals.byState[state]; total.estimated > 0 && total.estimated == total.count {
			details = append(details, StatRow{Label: "Estimated schema tokens · " + StateLabel(state), Value: fmt.Sprintf("~%d", total.tokens)})
		}
	}
	if catalogue.Basis == "last_plan" && catalogue.Diagnostics != nil {
		details = append(details, definitionRecentEvents(catalogue.Diagnostics, authorized)...)
	}
	return details
}

func definitionPlanDetails(d *core.ToolDiscoveryDiagnostics, active int) []StatRow {
	var details []StatRow
	if mode := definitionTransition(d.ConfiguredMode, d.ResolvedMode, "eager", "deferred"); mode != "" {
		details = append(details, StatRow{Label: "Discovery mode", Value: mode})
	}
	if strategy := definitionTransition(d.ConfiguredStrategy, d.Strategy, "native", "portable", "delegated"); strategy != "" {
		details = append(details, StatRow{Label: "Discovery strategy", Value: strategy})
	}
	if d.FallbackCount > 0 {
		// FallbackReason may contain a provider error, including request content.
		details = append(details, StatRow{Label: "Native fallback", Value: "Native discovery failed before committing output; switched to portable discovery"})
	}
	if d.ResolvedMode == "deferred" && (d.Strategy == "native" || d.Strategy == "portable") && d.DynamicLimit > 0 {
		details = append(details, StatRow{Label: "Dynamic working set", Value: fmt.Sprintf("%d / %d tools", active, d.DynamicLimit)})
	}
	return details
}

func definitionTransition(configured, resolved string, values ...string) string {
	if !slices.Contains(values, resolved) {
		resolved = ""
	}
	if configured != "auto" && !slices.Contains(values, configured) {
		return resolved
	}
	if resolved == "" {
		return configured
	}
	return configured + " → " + resolved
}

func definitionRecentEvents(d *core.ToolDiscoveryDiagnostics, authorized map[string]Definition) []StatRow {
	var details []StatRow
	for _, event := range d.Recent {
		row := authorized[event.Name]
		if row.Name == "" || (event.Namespace != "" && event.Namespace != row.Namespace) || (event.ChildName != "" && event.ChildName != row.ChildName) {
			continue
		}
		details = append(details, definitionEvent("Recent activation", row.Name, definitionActivationReason(event.Reason)))
	}
	for _, event := range d.RecentEvictions {
		row := authorized[event.Name]
		if row.Name == "" {
			continue
		}
		var reason string
		switch event.Reason {
		case "never executed", "least recently used":
			reason = event.Reason
		}
		details = append(details, definitionEvent("Recent eviction", row.Name, reason))
	}
	return details
}

func definitionActivationReason(reason string) string {
	switch {
	case reason == "search", strings.HasPrefix(reason, "search:"):
		return "Loaded by tool search"
	case reason == "exact", strings.HasPrefix(reason, "exact:"):
		return "Loaded by explicit tool name"
	default:
		return ""
	}
}

func definitionEvent(label, name, reason string) StatRow {
	value := terminaltext.SanitizeSingleLine(name)
	if reason != "" {
		value += " — " + reason
	}
	return StatRow{Label: label, Value: value}
}
