package inspector

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/terminaltext"
	"github.com/term-llm/term-llm/internal/ui"
)

const toolPaneGap = " │ "

func toolListWidth(width int) int { return min(width/2, max(32, width/3)) }

func toolDetailWidth(width int) int {
	if narrowTools(width) {
		return max(0, width)
	}
	return width - toolListWidth(width) - xansi.StringWidth(toolPaneGap)
}

func (b *toolBrowser) view(width, height int, styles *ui.Styles) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	if styles == nil {
		styles = ui.DefaultStyles()
	}
	header, footer, bodyHeight := b.toolChrome(width, height)
	theme := styles.Theme()
	title := lipgloss.NewStyle().Bold(true).Foreground(theme.Text).Background(theme.Border)
	muted := lipgloss.NewStyle().Foreground(theme.Muted)
	header[0] = title.Render(toolPad(header[0], width))
	for i := 1; i < len(header); i++ {
		header[i] = muted.Render(header[i])
	}
	for i := range footer {
		footer[i] = muted.Render(footer[i])
	}
	body := b.toolViewBody(width, bodyHeight, styles)
	lines := append(header, body...)
	lines = append(lines, footer...)
	return strings.Join(lines, "\n")
}

func (b *toolBrowser) toolBodyHeight(width, height int) int {
	_, _, bodyHeight := b.toolChrome(width, height)
	return bodyHeight
}

func (b *toolBrowser) toolChrome(width, height int) (header, footer []string, bodyHeight int) {
	if width <= 0 || height <= 0 {
		return nil, nil, 0
	}
	header = b.toolHeader(width)
	footer = toolHintLines(b.toolHints(width), width)
	// Keep some content visible at small heights. The title and the first
	// help line have priority over secondary status and help lines.
	bodyReserve := min(3, max(1, height/3))
	header = header[:min(len(header), max(1, height-bodyReserve-1))]
	footer = footer[:min(len(footer), max(0, height-len(header)-bodyReserve))]
	return header, footer, height - len(header) - len(footer)
}

func (b *toolBrowser) toolHeader(width int) []string {
	count := "—"
	if b.defs != nil {
		count = fmt.Sprint(len(b.defs.Rows))
	}
	title := "Conversation Inspector · Tool definitions · " + count
	if xansi.StringWidth(title) > width {
		title = "Tool definitions · " + count
	}
	lines := []string{title}
	if b.searching {
		lines = append(lines, toolSearchLine(b.query, width))
	}
	if b.notice != "" {
		lines = append(lines, toolOneLine(b.notice))
	}
	lines = append(lines, strings.Split(xansi.Wrap(b.toolBasis(), width, ""), "\n")...)
	if b.defs != nil {
		if summary := b.toolMCPCounts(); summary != "" {
			lines = append(lines, strings.Split(xansi.Wrap(summary, width, ""), "\n")...)
		}
		if !b.details {
			state := "All states"
			if b.state != "" && b.state != "all" {
				state = inspect.StateLabel(b.state)
			}
			source := "Source: " + toolSourceLabel(b.source)
			filters := toolClip(source, max(1, width-xansi.StringWidth(state)-9)) + "  State: " + state
			matching := fmt.Sprintf("%d of %s", len(b.rows), count)
			if !b.searching {
				query := toolOneLine(b.query)
				if query == "" {
					query = "Filter by server or tool"
				}
				matching += "  ·  " + query
			}
			lines = append(lines, filters, matching)
		}
	}
	for i := range lines {
		lines[i] = toolClip(lines[i], width)
	}
	return lines
}

func toolSearchLine(query string, width int) string {
	const prompt, cursor, ellipsis = "Search: ", "▏", "…"
	query = toolOneLine(query)
	if extra := xansi.StringWidth(prompt+query+cursor) - width; extra > 0 {
		// Trim whole graphemes: cutting through a double-width character
		// would leave the cursor outside the search line.
		extra += xansi.StringWidth(ellipsis)
		for extra > 0 && query != "" {
			cluster, cells := xansi.FirstGraphemeCluster(query, xansi.GraphemeWidth)
			query = query[len(cluster):]
			extra -= cells
		}
		query = ellipsis + query
	}
	return prompt + query + cursor
}

func (b *toolBrowser) toolBasis() string {
	if b.defs == nil {
		return "Current runtime · Tool definitions unavailable."
	}
	basis := inspect.BasisLabel(b.defs.Basis)
	if basis != "Current runtime" {
		basis = "Current runtime · " + basis
	}
	if b.defs.NativeSearch {
		basis += " · Native search available"
	}
	return basis
}

func (b *toolBrowser) toolMCPCounts() string {
	servers, states := make(map[string]bool), make(map[string]int)
	for _, server := range b.defs.Servers {
		servers[server.Name] = true
	}
	for _, row := range b.defs.Rows {
		if row.Source == "mcp" {
			servers[row.Server] = true
			states[row.State]++
		}
	}
	if len(servers) == 0 {
		return ""
	}
	serverLabel := "servers"
	if len(servers) == 1 {
		serverLabel = "server"
	}
	parts := []string{fmt.Sprintf("MCP: %d %s", len(servers), serverLabel)}
	for _, state := range []string{"pinned", "active", "deferred", "client_deferred", "pending_reload", "unknown"} {
		if n := states[state]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, strings.ToLower(inspect.StateLabel(state))))
		}
	}
	return strings.Join(parts, " · ")
}

func toolSourceLabel(source string) string {
	switch source {
	case "local":
		return "Local tools"
	case "mcp":
		return "MCP"
	default:
		if server, ok := strings.CutPrefix(source, "server:"); ok {
			return "MCP / " + toolOneLine(server)
		}
		return "All sources"
	}
}

func (b *toolBrowser) toolHints(width int) []string {
	if b.searching {
		return []string{"Enter:apply", "Esc:cancel"}
	}
	if b.details {
		return []string{"i/Esc:back", "↑/↓/Pg:scroll", "R:reread", "q:close"}
	}
	hints := []string{"t:history", "R:reread", "q:close"}
	if b.defs == nil {
		return hints
	}
	row, selected := b.toolViewRow()
	switch {
	case narrowTools(width) && b.detail && selected:
		hints[0] = "Esc:list"
	case narrowTools(width) && selected:
		hints = append(hints, "Enter:detail")
	}
	if selected {
		hints = append(hints, "j/k:select")
		if !narrowTools(width) || b.detail {
			hints = append(hints, "↑/↓/Pg:scroll")
			if row.BlockID != "" {
				format := "s:JSON"
				if b.format == "definition" {
					format = "s:parameters"
				}
				hints = append(hints, format)
			}
			if row.CatalogueID != "" {
				format := "r:catalogue"
				if b.format == "catalogue" {
					format = "r:parameters"
				}
				hints = append(hints, format)
			}
		}
	}
	hints = append(hints, "/:search", "m:source")
	if slices.ContainsFunc(b.defs.Rows, func(row inspect.Definition) bool { return row.State != "" }) {
		hints = append(hints, "f:state")
	}
	if b.toolFiltersActive() {
		hints = append(hints, "c:clear filters")
	}
	if len(b.defs.Details) > 0 {
		hints = append(hints, "i:details")
	}
	return hints
}

func toolHintLines(hints []string, width int) []string {
	var lines []string
	line := ""
	for _, hint := range hints {
		if line == "" {
			line = toolClip(hint, width)
		} else if xansi.StringWidth(line)+2+xansi.StringWidth(hint) > width {
			lines = append(lines, line)
			line = toolClip(hint, width)
		} else {
			line += "  " + hint
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func (b *toolBrowser) toolFiltersActive() bool {
	return strings.TrimSpace(b.query) != "" || (b.source != "" && b.source != "all") || (b.state != "" && b.state != "all")
}

func (b *toolBrowser) toolViewRow() (inspect.Definition, bool) {
	if b.selected < 0 || b.selected >= len(b.rows) {
		return inspect.Definition{}, false
	}
	return b.rows[b.selected], true
}

func (b *toolBrowser) toolViewBody(width, height int, styles *ui.Styles) []string {
	if height <= 0 {
		return nil
	}
	if b.details {
		return b.toolScrollBody(b.toolDiagnostics(width), width, height)
	}
	row, selected := b.toolViewRow()
	if b.defs == nil || (narrowTools(width) && (!b.detail || !selected)) {
		return b.toolList(width, height, styles)
	}
	var details []string
	detailWidth := toolDetailWidth(width)
	if selected {
		details = toolDetailLines(b.defs, row, b.format, detailWidth, styles)
	}
	details = b.toolScrollBody(details, detailWidth, height)
	if narrowTools(width) {
		return details
	}
	listWidth := toolListWidth(width)
	list := b.toolList(listWidth, height, styles)
	divider := lipgloss.NewStyle().Foreground(styles.Theme().Border).Render(toolPaneGap)
	for i := range list {
		list[i] = toolPad(list[i], listWidth) + divider + details[i]
	}
	return list
}

func (b *toolBrowser) toolScrollBody(lines []string, width, height int) []string {
	b.offset = min(max(0, b.offset), max(0, len(lines)-height))
	return toolViewport(lines[b.offset:], width, height)
}

func toolViewport(lines []string, width, height int) []string {
	visible := make([]string, height)
	for i := 0; i < min(height, len(lines)); i++ {
		visible[i] = toolClip(lines[i], width)
	}
	return visible
}

func (b *toolBrowser) toolDiagnostics(width int) []string {
	lines := []string{"Discovery details"}
	if b.defs == nil {
		return lines
	}
	for _, server := range b.defs.Servers {
		if server.Status != "" {
			status := "MCP / " + toolOneLine(server.Name) + ": " + toolOneLine(server.Status)
			lines = append(lines, strings.Split(xansi.Wrap(status, width, ""), "\n")...)
		}
	}
	for _, stat := range b.defs.Details {
		label := toolOneLine(stat.Label)
		value := toolOneLine(stat.Value)
		if stat.Time != nil {
			value = strings.TrimSpace(value + " " + stat.Time.Local().Format(time.DateTime))
		}
		if value != "" {
			label += ": " + value
		}
		lines = append(lines, strings.Split(xansi.Wrap(label, width, ""), "\n")...)
	}
	return lines
}

func (b *toolBrowser) toolList(width, height int, styles *ui.Styles) []string {
	if b.defs == nil {
		return toolViewport([]string{"No current snapshot. R:reread without loading the runtime."}, width, height)
	}
	groups := b.toolServerGroups()
	var lines []string
	if len(b.rows) == 0 {
		if b.toolFiltersActive() {
			lines = append(lines, "No matches. c:clear filters")
		} else {
			lines = append(lines, "No tool definitions available.")
		}
	}
	theme := styles.Theme()
	heading := lipgloss.NewStyle().Bold(true).Foreground(theme.Primary)
	muted := lipgloss.NewStyle().Foreground(theme.Muted)
	selected := lipgloss.NewStyle().Bold(true).Foreground(theme.Text)
	selectedLine, selectedGroup := -1, -1
	for _, group := range groups {
		groupLine := len(lines)
		lines = append(lines, heading.Render(toolClip(group.label, width)))
		if group.status != "" {
			status := xansi.Wrap("  "+group.status, width, "")
			for _, line := range strings.Split(status, "\n") {
				lines = append(lines, muted.Render(toolClip(line, width)))
			}
		}
		for _, index := range group.indexes {
			line := toolListEntry(b.rows[index], index == b.selected, width)
			if index == b.selected {
				selectedLine, selectedGroup = len(lines), groupLine
				line = selected.Render(line)
			}
			lines = append(lines, line)
		}
	}
	start := max(0, selectedLine-height+1)
	if height > 1 && selectedGroup >= 0 && start > selectedGroup {
		// Keep the selected row identifiable even when its server heading
		// has scrolled out of the visible list.
		return toolViewport(append([]string{lines[selectedGroup]}, lines[start+1:]...), width, height)
	}
	return toolViewport(lines[start:], width, height)
}

type toolViewGroup struct {
	label, status string
	indexes       []int
}

func (b *toolBrowser) toolServerGroups() []toolViewGroup {
	byServer := make(map[string]toolViewGroup)
	statuses := make(map[string]string, len(b.defs.Servers))
	local := toolViewGroup{label: "Local tools"}
	query := strings.ToLower(strings.TrimSpace(b.query))
	for _, server := range b.defs.Servers {
		statuses[server.Name] = toolOneLine(server.Status)
		if b.source == "local" || (strings.HasPrefix(b.source, "server:") && b.source != "server:"+server.Name) {
			continue
		}
		if query == "" || strings.Contains(strings.ToLower(server.Name), query) {
			byServer[server.Name] = toolViewGroup{}
		}
	}
	for i, row := range b.rows {
		if row.Source != "mcp" {
			local.indexes = append(local.indexes, i)
			continue
		}
		group := byServer[row.Server]
		group.indexes = append(group.indexes, i)
		byServer[row.Server] = group
	}
	keys := make([]string, 0, len(byServer))
	for server := range byServer {
		keys = append(keys, server)
	}
	slices.Sort(keys)
	groups := make([]toolViewGroup, 0, len(keys)+1)
	for _, server := range keys {
		group := byServer[server]
		group.label = "MCP / " + toolOneLine(server)
		group.status = statuses[server]
		groups = append(groups, group)
	}
	if len(local.indexes) > 0 {
		local.label = fmt.Sprintf("%s · %d", local.label, len(local.indexes))
		groups = append(groups, local)
	}
	return groups
}

func toolListEntry(row inspect.Definition, selected bool, width int) string {
	prefix := "  "
	if selected {
		prefix = "> "
	}
	name, label := toolRowName(row), ""
	if row.Source == "mcp" {
		if row.State != "" {
			label = inspect.StateLabel(row.State)
		}
	} else if row.Source == "helper" {
		label = "Discovery helper"
	}
	name = toolOneLine(name)
	nameWidth := width - xansi.StringWidth(label) - len(prefix) - 2
	if label == "" || nameWidth < 3 {
		return toolClip(prefix+name, width)
	}
	return prefix + toolPad(toolClip(name, nameWidth), nameWidth) + "  " + label
}

func toolOneLine(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, terminaltext.Sanitize(text))
	return strings.ReplaceAll(strings.ReplaceAll(text, "\n", " "), "\t", " ")
}

func toolClip(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return xansi.Truncate(text, width, "…")
}

func toolPad(text string, width int) string {
	return text + strings.Repeat(" ", max(0, width-xansi.StringWidth(text)))
}
