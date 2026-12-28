package chat

import (
	"slices"
	"testing"

	"github.com/term-llm/term-llm/internal/mcp"
)

func TestUpdateCompletions_MCPArguments(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := newTestChatModel(false)
	m.mcpManager = mcp.NewManagerWithConfig(&mcp.Config{Servers: map[string]mcp.ServerConfig{
		"Filesystem": {}, "test-filesystem": {},
	}})
	for _, tt := range []struct {
		input string
		want  []string
	}{
		{"/MCP LoGiN SYSTEM", []string{"MCP LoGiN Filesystem", "MCP LoGiN test-filesystem"}},
		{"/MCP ADD PLAYWR", []string{"mcp add playwright"}},
		{"/MCP ADD FILESYSTEM", nil},
	} {
		t.Run(tt.input, func(t *testing.T) {
			m.completions.Show()
			m.setTextareaValue(tt.input)
			m.updateCompletions()
			if visible := m.completions.IsVisible(); visible != (len(tt.want) > 0) {
				t.Fatalf("completion popup visible = %t, want %t", visible, len(tt.want) > 0)
			}
			if len(tt.want) > 0 {
				if got := completionNames(m.completions.filtered); !slices.Equal(got, tt.want) {
					t.Fatalf("completions = %v, want %v", got, tt.want)
				}
			}
		})
	}
}
