package chat

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestBranchTreeViewGroupsVisibleRows(t *testing.T) {
	d := NewDialogModel(nil)
	d.SetSize(80, 17) // Four item slots.
	d.showSessionItems(DialogBranchTree, "Tree", []DialogItem{
		{Label: "Outside the viewport"},
		{Label: "Also outside", Category: "Paths"},
		{Label: "First visible", Category: "Paths", Description: "Line one\nLine two"},
		{Label: "Uncategorized"},
		{Label: "Same category", Category: "Paths"},
		{ID: "selected", Label: "Selected row", Category: "Branch points"},
	}, "selected")

	lines := strings.Split(ui.StripANSI(d.View()), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(strings.TrimSuffix(strings.TrimPrefix(line, "│  "), "│"), " ")
	}
	body := strings.Join(lines, "\n")
	want := "\nPaths\n  First visible\n    Line one\n    Line two\n  Uncategorized\n  Same category\n\nBranch points\n❯ Selected row\n"
	if !strings.Contains(body, want) || strings.Contains(body, "Outside the viewport") || strings.Contains(body, "Also outside") {
		t.Fatalf("unexpected visible rows:\n%s", body)
	}
}

func TestBranchTreeViewStylesSelectedPathMarkers(t *testing.T) {
	theme := ui.DefaultTheme()
	theme.Success = lipgloss.Color("#123456") // Distinct from Primary.
	d := NewDialogModel(ui.NewStyledWithTheme(nil, theme))
	selection := lipgloss.NewStyle().Background(theme.Primary).Foreground(lipgloss.Color("0"))
	for _, tt := range []struct {
		name              string
		active, unvisited bool
		marker            string
	}{
		{name: "idle", marker: selection.Render("○")},
		{name: "unvisited", unvisited: true, marker: selection.Bold(true).Render("●")},
		{name: "active takes precedence", active: true, unvisited: true, marker: selection.Bold(true).Foreground(theme.Success).Render("●")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d.showSessionItems(DialogBranchTree, "Tree", []DialogItem{
				{ID: "path", Label: "Path", TreePath: true, TreePathActive: tt.active, TreePathUnvisited: tt.unvisited},
			}, "path")
			view := d.View()
			if want := selection.Render("❯ ") + tt.marker + selection.Render(" Path"); !strings.Contains(view, want) {
				t.Fatalf("missing styled row %q:\n%s", want, view)
			}
		})
	}
}
