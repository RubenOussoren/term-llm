package inspector

import (
	"fmt"
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
)

func toolViewFixture() *inspect.Definitions {
	defs := &inspect.Definitions{
		Basis: "last_plan",
		Servers: []core.CatalogueServer{
			{Name: "linear"}, {Name: "github"}, {Name: "docs", Status: "Failed to connect"},
		},
		Details: []inspect.StatRow{{Label: "Discovery mode", Value: "auto → deferred"}},
	}
	for i := 0; i < 8; i++ {
		defs.Rows = append(defs.Rows, inspect.Definition{Name: fmt.Sprintf("local_%02d", i), Source: "local"})
	}
	for i, state := range []string{"active", "pinned", "deferred", "deferred", "active", "deferred", "deferred"} {
		server := "github"
		if i >= 4 {
			server = "linear"
		}
		name := fmt.Sprintf("tool_%02d", i)
		defs.Rows = append(defs.Rows, inspect.Definition{
			Name: server + "__" + name, OriginalName: name, Source: "mcp", Server: server, State: state,
		})
	}
	return defs
}

func TestToolViewGroupedListAndFilterCounts(t *testing.T) {
	b := newToolBrowser(toolViewFixture())
	plain := xansi.Strip(b.view(112, 29, nil))
	for _, text := range []string{
		"Tool definitions · 15", "MCP discovery: last plan", "3 servers · 1 pinned · 2 active · 4 deferred",
		"15 of 15", "MCP / docs", "Failed to connect", "MCP / github", "MCP / linear", "Local tools · 8",
		"> tool_00", "github__tool_00", "i:details", "q:close",
	} {
		if !strings.Contains(plain, text) {
			t.Errorf("wide view is missing %q:\n%s", text, plain)
		}
	}
	if strings.Index(plain, "MCP / docs") > strings.Index(plain, "MCP / github") ||
		strings.Index(plain, "MCP / linear") > strings.Index(plain, "Local tools · 8") {
		t.Errorf("server groups should be ordered by name, before local tools:\n%s", plain)
	}
	b.state = "deferred"
	b.filter(b.currentRow())
	plain = xansi.Strip(b.view(112, 22, nil))
	for _, text := range []string{"4 of 15", "State: Deferred", "3 servers · 1 pinned · 2 active · 4 deferred", "c:clear filters"} {
		if !strings.Contains(plain, text) {
			t.Errorf("filtered view is missing %q:\n%s", text, plain)
		}
	}
	b.query = "not_found"
	b.filter(b.currentRow())
	plain = xansi.Strip(b.view(112, 22, nil))
	if !strings.Contains(plain, "0 of 15") || !strings.Contains(plain, "No matches. c:clear filters") {
		t.Errorf("no-match view lacks a count or recovery action:\n%s", plain)
	}
}

func TestToolViewNarrowListAndDetail(t *testing.T) {
	b := newToolBrowser(toolViewFixture())
	plain := xansi.Strip(b.view(53, 18, nil))
	if !strings.Contains(plain, "Enter:detail") || strings.Contains(plain, "github__tool_00") || strings.Contains(plain, toolPaneGap) {
		t.Fatalf("narrow list should not expose the detail pane:\n%s", plain)
	}
	b.detail = true
	plain = xansi.Strip(b.view(53, 18, nil))
	if !strings.Contains(plain, "github__tool_00") || !strings.Contains(plain, "Esc:list") || strings.Contains(plain, "MCP / docs") {
		t.Fatalf("narrow detail should replace the list:\n%s", plain)
	}
	if strings.Contains(plain, "r:catalogue") || strings.Contains(plain, "s:JSON") {
		t.Errorf("view offered unavailable formats:\n%s", plain)
	}
	plain = xansi.Strip(b.view(100, 18, nil))
	if !strings.Contains(plain, toolPaneGap) || !strings.Contains(plain, "> tool_00") || !strings.Contains(plain, "github__tool_00") {
		t.Fatalf("resize should restore split view without changing selection:\n%s", plain)
	}
}

func TestToolViewBoundsAndControls(t *testing.T) {
	defs := toolViewFixture()
	defs.Servers[0].Status = "Auth\tneeded\x1b[2J\nnow\u202e"
	defs.Rows[len(defs.Rows)-1].OriginalName = strings.Repeat("整", 40)
	b := newToolBrowser(defs)
	for _, size := range [][2]int{{0, 8}, {80, 0}, {1, 1}, {18, 4}, {42, 22}, {84, 22}, {85, 22}, {120, 24}} {
		width, height := size[0], size[1]
		for _, mode := range []string{"list", "detail", "diagnostics", "search"} {
			b.detail, b.details, b.searching = mode == "detail", mode == "diagnostics", mode == "search"
			view := b.view(width, height, nil)
			if width == 0 || height == 0 {
				if view != "" {
					t.Errorf("empty terminal rendered %q", view)
				}
				continue
			}
			lines := strings.Split(view, "\n")
			if len(lines) != height {
				t.Errorf("%s at %dx%d has %d lines", mode, width, height, len(lines))
			}
			for _, line := range lines {
				if xansi.StringWidth(line) > width || strings.Contains(line, "\x1b[2J") || strings.ContainsAny(line, "\t\u202e") {
					t.Errorf("%s at %dx%d emitted an overflowing or unsafe line %q", mode, width, height, line)
				}
			}
		}
	}
}

func TestToolViewSearchKeepsTypedTailVisible(t *testing.T) {
	b := newToolBrowser(toolViewFixture())
	b.searching = true
	b.query = strings.Repeat("界", 40) + "needle "
	plain := xansi.Strip(b.view(42, 20, nil))
	if !strings.Contains(plain, "Search: …") || !strings.Contains(plain, "needle ▏") ||
		!strings.Contains(plain, "Esc:cancel") || strings.Contains(plain, "q:close") {
		t.Errorf("search should show the end of the query, cursor, and search-only hints:\n%s", plain)
	}
}

func TestToolViewScrollsSelectionAndDetail(t *testing.T) {
	defs := toolViewFixture()
	defs.Rows[7].Description = strings.Repeat("Long description\n", 40) + "DETAIL TAIL"
	b := newToolBrowser(defs)
	b.selected = len(b.rows) - 1
	b.offset = 1000
	plain := xansi.Strip(b.view(100, 12, nil))
	for _, text := range []string{"Local tools · 8", "> local_07", "DETAIL TAIL"} {
		if !strings.Contains(plain, text) {
			t.Errorf("scrolled view is missing %q:\n%s", text, plain)
		}
	}
	if b.offset >= 1000 || b.offset <= 0 {
		t.Errorf("detail offset was not clamped to a scrollable range: %d", b.offset)
	}
	b.offset = 0
	b.details = true
	plain = xansi.Strip(b.view(100, 16, nil))
	for _, text := range []string{"Discovery details", "Discovery mode: auto → deferred", "MCP / docs: Failed to connect", "i/Esc:back"} {
		if !strings.Contains(plain, text) {
			t.Errorf("diagnostics view is missing %q:\n%s", text, plain)
		}
	}
}

func TestToolViewDistinguishesUnavailableAndEmpty(t *testing.T) {
	unavailable := xansi.Strip(newToolBrowser(nil).view(100, 12, nil))
	empty := xansi.Strip(newToolBrowser(&inspect.Definitions{Basis: "local"}).view(100, 12, nil))
	if !strings.Contains(unavailable, "Tool definitions · —") || !strings.Contains(unavailable, "unavailable") ||
		!strings.Contains(empty, "Tool definitions · 0") || !strings.Contains(empty, "0 of 0") {
		t.Errorf("unavailable and empty snapshots should be distinct:\n%s\n%s", unavailable, empty)
	}
}
