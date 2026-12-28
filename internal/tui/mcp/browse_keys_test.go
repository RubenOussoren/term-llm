package mcp

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/mcp"
)

func TestUpdate_KeyboardFocusAndNavigation(t *testing.T) {
	m := New("")
	m.servers = make([]mcp.RegistryServerWrapper, 2)

	for _, step := range []struct {
		name    string
		key     rune
		focused bool
		cursor  int
	}{
		{"first down blurs input", tea.KeyDown, false, 0},
		{"second down moves selection", tea.KeyDown, false, 1},
		{"down stops at last server", tea.KeyDown, false, 1},
		{"tab restores input focus", tea.KeyTab, true, 1},
		{"escape blurs input", tea.KeyEsc, false, 1},
	} {
		_, cmd := m.Update(tea.KeyPressMsg{Code: step.key})
		if cmd != nil || m.input.Focused() != step.focused || m.cursor != step.cursor {
			t.Fatalf("%s: got command=%t, focused=%t, cursor=%d; want no command, focused=%t, cursor=%d",
				step.name, cmd != nil, m.input.Focused(), m.cursor, step.focused, step.cursor)
		}
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if cmd == nil {
		t.Fatal("escape in selection mode returned no command")
	}
	msg := cmd()
	if _, ok := msg.(tea.QuitMsg); !ok {
		t.Fatalf("escape in selection mode returned %T, want tea.QuitMsg", msg)
	}
}
