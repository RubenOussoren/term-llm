package inspect

import (
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
)

func TestDefinitionDetailsAuthorizedRows(t *testing.T) {
	catalogue := &core.ToolCatalogue{
		Basis:   "last_plan",
		Servers: []core.CatalogueServer{{Name: "ready-empty"}, {Name: "linear"}, {Name: "github"}},
		Diagnostics: &core.ToolDiscoveryDiagnostics{
			ConfiguredMode: "auto", ResolvedMode: "deferred", ConfiguredStrategy: "auto", Strategy: "portable",
			FallbackCount: 1, FallbackReason: "private provider error",
			DynamicActive: 987, DynamicLimit: 16, DeferredCount: 987, DeferredTokens: 987, EvictionCount: 987,
			Reason: "private mode explanation", StrategyReason: "private strategy explanation",
			Servers: []core.ToolDiscoveryServerDiagnostic{{Name: "private server", Total: 987}},
			Recent: []core.ToolActivationDiagnostic{
				{Name: "github__search_issues", Namespace: "github", ChildName: "search_issues", Reason: "search: private query"},
				{Name: "github__get", Reason: "exact: private arguments"},
				{Name: "linear__search_issues", Namespace: "private mismatched namespace", Reason: "search: private query"},
				{Name: "private tool", Reason: "search: private query"},
				{Name: "local_tool", Reason: "search: private query"},
			},
			RecentEvictions: []core.ToolEvictionDiagnostic{
				{Name: "linear__search_issues", Reason: "least recently used"},
				{Name: "private tool", Reason: "never executed"},
			},
		},
	}
	rows := []Definition{
		{Name: "local_tool", Source: "local", EstimatedTokens: 987},
		{Name: "github__get", Source: "mcp", Server: "github", State: "pinned", EstimatedTokens: 32},
		{Name: "github__search_issues", Source: "mcp", Server: "github", Namespace: "github", ChildName: "search_issues", State: "active", EstimatedTokens: 76},
		{Name: "linear__search_issues", Source: "mcp", Server: "linear", State: "deferred", EstimatedTokens: 54},
		{Name: "linear__update", Source: "mcp", Server: "linear", State: "client_deferred"},
		{Name: "linear__create", Source: "mcp", Server: "linear", State: "pending_reload"},
	}
	want := `Discovery mode: auto → deferred
Discovery strategy: auto → portable
Native fallback: Native discovery failed before committing output; switched to portable discovery
Dynamic working set: 1 / 16 tools
MCP tools: 5 tools · 1 pinned · 1 active · 1 deferred · 1 client-deferred · 1 pending reload
Server: github: 2 tools · 1 pinned · 1 active
Server: linear: 3 tools · 1 deferred · 1 client-deferred · 1 pending reload
Server: ready-empty: 0 tools
Estimated schema tokens · Pinned: ~32
Estimated schema tokens · Active: ~76
Estimated schema tokens · Deferred: ~54
Recent activation: github__search_issues — Loaded by tool search
Recent activation: github__get — Loaded by explicit tool name
Recent eviction: linear__search_issues — least recently used
`
	if got := rowText(definitionDetails(catalogue, rows)); got != want {
		t.Errorf("definition details:\n%s\nwant:\n%s", got, want)
	}
}

func TestDefinitionDetailsWithoutCurrentPlan(t *testing.T) {
	if got := definitionDetails(nil, nil); len(got) != 0 {
		t.Errorf("local-only details = %+v", got)
	}
	for _, basis := range []string{"no_plan", "stale"} {
		t.Run(basis, func(t *testing.T) {
			catalogue := &core.ToolCatalogue{
				Basis: basis,
				Diagnostics: &core.ToolDiscoveryDiagnostics{
					ConfiguredMode: "auto", ResolvedMode: "deferred", DynamicLimit: 8,
					Recent: []core.ToolActivationDiagnostic{{Name: "current", Reason: "search: private query"}},
				},
			}
			rows := []Definition{{Name: "current", Source: "mcp", Server: "server", State: "unknown"}}
			const want = "MCP tools: 1 tool · 1 unknown\nServer: server: 1 tool · 1 unknown\n"
			if got := rowText(definitionDetails(catalogue, rows)); got != want {
				t.Errorf("details without a current plan:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestDefinitionDetailsOmitUnsafeAndUnknownValues(t *testing.T) {
	const server = "server\x1b[31m\nbranch"
	const tool = "tool\x1b]0;private escape text\x07\tname"
	catalogue := &core.ToolCatalogue{
		Basis: "last_plan",
		Diagnostics: &core.ToolDiscoveryDiagnostics{
			ConfiguredMode: "private mode", Strategy: "private strategy",
			Recent:          []core.ToolActivationDiagnostic{{Name: "ambiguous", Reason: "exact: private query"}, {Name: tool, Reason: "private activation reason"}},
			RecentEvictions: []core.ToolEvictionDiagnostic{{Name: tool, Reason: "private eviction reason"}},
		},
	}
	rows := []Definition{
		{Name: tool, Source: "mcp", Server: server, State: "active", EstimatedTokens: 12},
		{Name: "ambiguous", Source: "mcp", Server: server, State: "active"},
		{Name: "ambiguous", Source: "mcp", Server: "other", State: "pinned", EstimatedTokens: 3},
	}
	got := rowText(definitionDetails(catalogue, rows))
	for _, want := range []string{"Server: server branch: 2 tools · 2 active\n", "Recent activation: tool name\n", "Recent eviction: tool name\n", "Estimated schema tokens · Pinned: ~3\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"private", "\x1b", "\t", "ambiguous", "Estimated schema tokens · Active", "Dynamic working set"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unexpected %q in:\n%s", forbidden, got)
		}
	}
}
