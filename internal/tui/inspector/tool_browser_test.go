package inspector

import (
	"fmt"
	"slices"
	"testing"

	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
)

func toolBrowserFixture() *inspect.Definitions {
	mcp := func(server, original, flat, state string) inspect.Definition {
		return inspect.Definition{
			ID: flat, Name: flat, Source: "mcp", Server: server, OriginalName: original,
			State: state, BlockID: flat + "-definition", CatalogueID: flat + "-catalogue",
		}
	}
	rows := []inspect.Definition{
		mcp("linear", "search_issues", "linear__search_issues_2", "deferred"),
		mcp("github", "search_issues", "github__search_issues", "active"),
		mcp("docs", "get_page", "docs__get_page", "active"),
		mcp("github", "get_issue", "github__get_issue", "pinned"),
		mcp("docs", "search", "docs__search", "deferred"),
		mcp("linear", "get_issue", "linear__get_issue", "deferred"),
		mcp("github", "create_issue", "github__create_issue", "deferred"),
	}
	rows[0].Namespace, rows[0].ChildName = "linear-issues", "recherche_été"
	for i := range 7 {
		name := fmt.Sprintf("local_%d", i)
		rows = append(rows, inspect.Definition{ID: name, Name: name, Source: "local"})
	}
	rows = append(rows, inspect.Definition{ID: "tool_search", Name: "tool_search", Source: "helper"})
	return &inspect.Definitions{
		Rows: rows,
		Servers: []core.CatalogueServer{
			{Name: "docs"}, {Name: "github"}, {Name: "linear"}, {Name: "waiting", Status: "Starting"},
		},
		Details: []inspect.StatRow{{Label: "Mode", Value: "Deferred"}},
	}
}

func TestToolBrowserCombinesFiltersAndGroupsRows(t *testing.T) {
	defs := toolBrowserFixture()
	b := newToolBrowser(defs)
	if len(b.rows) != 15 {
		t.Fatalf("rows = %d, want 15", len(b.rows))
	}
	var groups []string
	for _, row := range b.rows {
		group := row.Server
		if row.Source != "mcp" {
			group = "local"
		}
		groups = append(groups, group)
	}
	if got := slices.Compact(groups); !slices.Equal(got, []string{"docs", "github", "linear", "local"}) {
		t.Fatalf("contiguous groups = %v", got)
	}
	if defs.Rows[0].Server != "linear" {
		t.Fatal("sorting the browser mutated the shared snapshot")
	}

	const width, height = 100, 30
	b.key("m", width, height)
	if b.source != "local" || len(b.rows) != 8 {
		t.Fatalf("local (including helper) = %q, %d rows", b.source, len(b.rows))
	}
	b.key("m", width, height)
	b.key("m", width, height)
	b.key("m", width, height)
	if b.source != "server:github" || len(b.rows) != 3 {
		t.Fatalf("GitHub filter = %q, %d rows", b.source, len(b.rows))
	}
	b.key("f", width, height)
	b.key("f", width, height)
	b.key("f", width, height)
	if b.state != "deferred" || len(b.rows) != 1 || b.currentRow().Name != "github__create_issue" {
		t.Fatalf("GitHub + deferred = %q, %#v", b.state, b.rows)
	}
	b.key("/", width, height)
	b.key("X", width, height)
	b.key("enter", width, height)
	if len(b.rows) != 0 {
		t.Fatalf("GitHub + deferred + X = %#v, want no match", b.rows)
	}
	b.key("c", width, height)
	if len(b.rows) != 15 || b.source != "all" || b.state != "all" || b.query != "" {
		t.Fatal("clear filters did not restore all rows")
	}
}

func TestToolBrowserSearchAndCancel(t *testing.T) {
	b := newToolBrowser(toolBrowserFixture())
	const width, height = 100, 30
	search := func(query string) {
		t.Helper()
		b.key("/", width, height)
		for _, r := range query {
			b.key(string(r), width, height)
		}
	}
	search("SEARCH_ISSUES")
	b.key("enter", width, height)
	if len(b.rows) != 2 || b.rows[0].Server == b.rows[1].Server {
		t.Fatalf("case-insensitive original name search lost a server: %#v", b.rows)
	}
	b.key("j", width, height)
	b.key("s", width, height)
	b.key("down", width, height)
	search(" q") // q is text, not quit, while searching.
	if !b.searching || b.query != "SEARCH_ISSUES q" || len(b.rows) != 0 {
		t.Fatalf("search didn't capture text: %q, %#v", b.query, b.rows)
	}
	if got := b.key("esc", width, height); got != "" || b.searching || b.query != "SEARCH_ISSUES" ||
		b.currentRow().Name != "linear__search_issues_2" || b.format != "definition" || b.offset != 1 {
		t.Fatalf("escape did not restore the previous search and detail: %q, %+v", got, b)
	}
	b.key("c", width, height)
	search("linear-issues/recherche_étée")
	b.key("backspace", width, height)
	b.key("enter", width, height)
	if len(b.rows) != 1 || b.currentRow().Name != "linear__search_issues_2" {
		t.Fatalf("namespace/child search = %#v, query %q", b.rows, b.query)
	}
}

func TestToolBrowserNarrowNavigationAndDiagnostics(t *testing.T) {
	b := newToolBrowser(toolBrowserFixture())
	const width, height = 84, 30
	if !narrowTools(width) || narrowTools(width+1) {
		t.Fatal("narrow mode must end at width 85")
	}
	b.key("down", width, height)
	b.key("r", width, height)
	if b.selected != 1 || b.offset != 0 || b.format != "parameters" {
		t.Fatal("narrow list arrows must select without opening or scrolling a detail")
	}
	b.key("enter", width, height)
	b.key("r", width, height)
	b.key("pgdown", width, height)
	if !b.detail || b.format != "catalogue" || b.offset <= 0 {
		t.Fatal("narrow detail didn't open, change format, and scroll")
	}
	b.key("i", width, height)
	b.key("down", width, height)
	b.key("j", width, height)
	if !b.details || b.offset != 1 || b.selected != 1 {
		t.Fatal("diagnostics should scroll its own panel without changing selection")
	}
	if got := b.key("esc", width, height); got != "" || b.details || !b.detail || b.offset != 0 {
		t.Fatal("escape should close diagnostics before narrow detail")
	}
	if got := b.key("esc", width, height); got != "" || b.detail || b.selected != 1 {
		t.Fatal("escape should return to the narrow list without changing selection")
	}
	for key, want := range map[string]string{"esc": "close", "t": "close", "q": "quit", "R": "refresh"} {
		if got := b.key(key, width, height); got != want {
			t.Errorf("key %q = %q, want %q", key, got, want)
		}
	}
}

func TestToolBrowserReplacePreservesIdentityAndReportsLoss(t *testing.T) {
	defs := toolBrowserFixture()
	b := newToolBrowser(defs)
	const width, height = 84, 30
	b.key("j", width, height)
	previous := b.currentRow()
	b.key("enter", width, height)
	b.key("s", width, height)
	b.key("down", width, height)

	updated := &inspect.Definitions{Rows: slices.Clone(defs.Rows)}
	slices.Reverse(updated.Rows)
	idx := slices.IndexFunc(updated.Rows, func(row inspect.Definition) bool { return row.ID == previous.ID })
	updated.Rows[idx].BlockID = "fresh-body"
	b.replace(updated)
	if b.currentRow().ID != previous.ID || b.currentRow().BlockID != "fresh-body" ||
		b.format != "definition" || !b.detail || b.offset != 0 || b.notice != "" {
		t.Fatalf("refresh didn't preserve selection against the new snapshot: %+v", b)
	}

	b.replace(&inspect.Definitions{Rows: slices.Delete(slices.Clone(updated.Rows), idx, idx+1)})
	if b.notice == "" || b.detail || b.currentRow().ID == previous.ID || b.format != "parameters" {
		t.Fatalf("refresh didn't report selection loss and leave drilldown: %+v", b)
	}
	b.replace(nil)
	b.key("i", width, height)
	if b.defs != nil || len(b.rows) != 0 || b.details {
		t.Fatalf("unavailable snapshot should be navigable without rows or diagnostics: %+v", b)
	}
}
