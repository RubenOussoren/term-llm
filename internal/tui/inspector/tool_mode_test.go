package inspector

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestInspectorToolModePreservesHistory(t *testing.T) {
	text := strings.Repeat("A line of conversation history.\n", 120)
	messages := []session.Message{{
		Role: core.RoleAssistant, TextContent: text,
		Parts: []core.Part{{Type: core.PartText, Text: text}},
	}}
	m := NewWithConfig(messages, 100, 18, nil, nil, &Config{
		ToolSpecs: []core.ToolSpec{{Name: "legacy_inline_tool"}},
		Definitions: &inspect.Definitions{Basis: "local", Rows: []inspect.Definition{
			{ID: "one", Name: "alpha_lookup", Source: "local"},
			{ID: "two", Name: "bravo_lookup", Source: "local", Description: strings.Repeat("A line of tool detail.\n", 50)},
		}},
	})
	view := ui.StripANSI(m.View().Content)
	if !strings.Contains(view, "Conversation Inspector") || !strings.Contains(view, "t:tools · 2") {
		t.Fatalf("history title missing tools hint: %q", view)
	}
	if strings.Contains(strings.Join(m.contentLines, "\n"), "legacy_inline_tool") {
		t.Fatal("new definition snapshot should suppress the inline dump")
	}

	m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	wantScroll := m.viewportHeight() / 2
	if m.scrollY != wantScroll {
		t.Fatalf("d scrolled to %d, want %d", m.scrollY, wantScroll)
	}
	wantHistory := m.View().Content

	m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	if m.browser == nil || !strings.Contains(ui.StripANSI(m.View().Content), "alpha_lookup") {
		t.Fatal("t did not open the tool definitions view")
	}
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_ = m.View()
	if m.browser.selected != 1 || m.browser.offset != 1 || m.scrollY != wantScroll {
		t.Fatalf("tool input changed the wrong viewport: selection=%d detail=%d history=%d", m.browser.selected, m.browser.offset, m.scrollY)
	}
	m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	if m.browser != nil || m.View().Content != wantHistory {
		t.Fatal("returning from tools should restore the expanded, scrolled history")
	}
}

func TestInspectorToolModeRefreshResizeAndQuit(t *testing.T) {
	refreshes := 0
	m := NewWithConfig(nil, 100, 24, nil, nil, &Config{
		RefreshDefinitions: func() *inspect.Definitions {
			refreshes++
			return &inspect.Definitions{Basis: "local", Rows: []inspect.Definition{
				{ID: "one", Name: "alpha_lookup", Source: "local"},
				{ID: "two", Name: "bravo_lookup", Source: "local"},
			}}
		},
	})
	if !strings.Contains(ui.StripANSI(m.View().Content), "t:tools · —") {
		t.Fatal("history should indicate the snapshot is unavailable")
	}
	m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	if m.browser == nil || refreshes != 0 {
		t.Fatal("tools mode should open while unavailable, without reading a new snapshot")
	}
	m.Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	if refreshes != 1 || len(m.browser.rows) != 2 {
		t.Fatalf("refresh did not replace the snapshot: reads=%d rows=%d", refreshes, len(m.browser.rows))
	}
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.WindowSizeMsg{Width: 52, Height: 16})
	_ = m.View()
	if m.width != 52 || m.height != 16 || m.browser.selected != 1 {
		t.Fatal("resizing must apply new dimensions without resetting the selection")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.browser == nil || m.browser.detail {
		t.Fatal("Esc should close narrow detail before returning to history")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.browser != nil || !strings.Contains(ui.StripANSI(m.View().Content), "t:tools · 2") {
		t.Fatal("Esc should return to history and show the new snapshot count")
	}
	m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd != nil || m.browser == nil || !m.browser.searching {
		t.Fatal("q in search should not close the inspector")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if cmd == nil {
		t.Fatal("q in tools mode should close the inspector")
	}
	msg := cmd()
	if _, ok := msg.(CloseMsg); !ok {
		t.Fatalf("q in tools mode produced %T, want CloseMsg", msg)
	}
}

func TestInspectorCallJumpPreservesBrowserFilters(t *testing.T) {
	m := NewWithConfig([]session.Message{{Role: core.RoleAssistant, Parts: []core.Part{inspectorCall("call", "ls")}}}, 100, 18, nil, nil, &Config{Definitions: inspect.BuildDefinitions("session", []core.ToolSpec{{Name: "alpha"}, {Name: "shell"}}, nil)})
	press := func(r rune) { m.Update(tea.KeyPressMsg{Code: r, Text: string(r)}) }
	press('t')
	press('/')
	press('a')
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	press('t')
	if !strings.Contains(ui.StripANSI(m.View().Content), "enter:current definition · shell") {
		t.Fatal("missing current definition action")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.browser == nil || m.browser.currentRow().Name != "shell" {
		t.Fatal("jump did not open the call's current definition")
	}
	press('t')
	press('t')
	if m.browser.query != "a" || m.browser.currentRow().Name != "alpha" {
		t.Fatal("jump replaced the browser filters")
	}
}
