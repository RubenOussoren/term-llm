package inspector

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/term-llm/term-llm/internal/inspect"
)

type toolBrowser struct {
	defs     *inspect.Definitions
	rows     []inspect.Definition
	selected int
	offset   int

	query, source, state       string
	searching, detail, details bool
	format, notice             string

	searchQuery     string
	searchSelection inspect.Definition
	searchFormat    string
	searchOffset    int
}

func narrowTools(width int) bool { return width < 85 }

func newToolBrowser(defs *inspect.Definitions) *toolBrowser {
	b := &toolBrowser{source: "all", state: "all", format: "parameters"}
	b.replace(defs)
	return b
}

// replace rereads the index without changing filters or following a positional
// reference from the previous snapshot.
func (b *toolBrowser) replace(defs *inspect.Definitions) {
	previous := b.currentRow()
	b.defs = defs
	b.notice = ""
	b.offset = 0
	if defs == nil || len(defs.Details) == 0 {
		b.details = false
	}
	b.filter(previous)
	if previous.Name != "" && (defs == nil || !slices.ContainsFunc(defs.Rows, func(row inspect.Definition) bool {
		return sameToolRow(row, previous)
	})) {
		b.notice = "The selected definition is no longer available."
		b.detail = false
	}
	if len(b.rows) == 0 {
		b.detail = false
	}
}

func (b *toolBrowser) currentRow() inspect.Definition {
	if len(b.rows) == 0 {
		return inspect.Definition{}
	}
	return b.rows[b.selected]
}

func sameToolRow(a, b inspect.Definition) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID
	}
	return a.Name != "" && a.Name == b.Name && a.Source == b.Source && a.Server == b.Server &&
		a.OriginalName == b.OriginalName && a.Namespace == b.Namespace && a.ChildName == b.ChildName
}

func (b *toolBrowser) filter(previous inspect.Definition) {
	b.rows = b.rows[:0]
	if b.defs != nil {
		query := strings.ToLower(strings.TrimSpace(b.query))
		for _, row := range b.defs.Rows {
			if b.matches(row, query) {
				b.rows = append(b.rows, row)
			}
		}
		slices.SortFunc(b.rows, compareToolRows)
	}

	idx := slices.IndexFunc(b.rows, func(row inspect.Definition) bool { return sameToolRow(row, previous) })
	b.selected = max(0, idx)
	if idx < 0 || !b.formatAvailable(b.format) {
		b.format = "parameters"
		b.offset = 0
	}
}

func (b *toolBrowser) matches(row inspect.Definition, query string) bool {
	if b.state != "all" && row.State != b.state {
		return false
	}
	switch b.source {
	case "all":
	case "local":
		if row.Source != "local" && row.Source != "helper" {
			return false
		}
	case "mcp":
		if row.Source != "mcp" {
			return false
		}
	default:
		if row.Source != "mcp" || b.source != "server:"+row.Server {
			return false
		}
	}
	if query == "" {
		return true
	}
	text := strings.ToLower(strings.Join([]string{row.Name, row.Server + "/" + row.OriginalName, row.Namespace + "/" + row.ChildName}, " "))
	for term := range strings.FieldsSeq(query) {
		if !strings.Contains(text, term) {
			return false
		}
	}
	return true
}

func compareToolRows(a, b inspect.Definition) int {
	if (a.Source == "mcp") != (b.Source == "mcp") {
		if a.Source == "mcp" {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(a.Server, b.Server),
		cmp.Compare(toolRowName(a), toolRowName(b)), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
}

func toolRowName(row inspect.Definition) string {
	if row.OriginalName != "" {
		return row.OriginalName
	}
	return row.Name
}

func (b *toolBrowser) cycleSource() {
	var servers []string
	if b.defs != nil {
		for _, server := range b.defs.Servers {
			if server.Name != "" {
				servers = append(servers, "server:"+server.Name)
			}
		}
		for _, row := range b.defs.Rows {
			if row.Source == "mcp" && row.Server != "" {
				servers = append(servers, "server:"+row.Server)
			}
		}
	}
	slices.Sort(servers)
	options := append([]string{"all", "local", "mcp"}, slices.Compact(servers)...)
	b.source = nextToolFilter(options, b.source)
	b.filter(b.currentRow())
}

func (b *toolBrowser) cycleState() {
	options := []string{"all"}
	if b.defs != nil {
		for _, state := range []string{"pinned", "active", "deferred", "client_deferred", "pending_reload", "unknown"} {
			if slices.ContainsFunc(b.defs.Rows, func(row inspect.Definition) bool { return row.State == state }) {
				options = append(options, state)
			}
		}
	}
	b.state = nextToolFilter(options, b.state)
	b.filter(b.currentRow())
}

func nextToolFilter(options []string, current string) string {
	return options[(slices.Index(options, current)+1)%len(options)]
}

func (b *toolBrowser) clearFilters() {
	b.query, b.source, b.state = "", "all", "all"
	b.filter(b.currentRow())
}

func (b *toolBrowser) selectRow(delta int) {
	idx := min(max(0, b.selected+delta), max(0, len(b.rows)-1))
	if idx != b.selected {
		b.selected = idx
		b.offset = 0
		b.format = "parameters"
	}
}

func (b *toolBrowser) formatAvailable(format string) bool {
	row := b.currentRow()
	switch format {
	case "definition":
		return row.BlockID != ""
	case "catalogue":
		return row.CatalogueID != ""
	default:
		return true
	}
}

func (b *toolBrowser) toggleFormat(format string) {
	if b.format == format {
		b.format, b.offset = "parameters", 0
	} else if b.formatAvailable(format) {
		b.format, b.offset = format, 0
	}
}

func (b *toolBrowser) beginSearch() {
	b.searching = true
	b.searchQuery, b.searchSelection = b.query, b.currentRow()
	b.searchFormat, b.searchOffset = b.format, b.offset
}

func (b *toolBrowser) searchKey(key string) {
	previous := b.currentRow()
	switch key {
	case "esc":
		b.searching = false
		b.query = b.searchQuery
		b.filter(b.searchSelection)
		if sameToolRow(b.currentRow(), b.searchSelection) && b.formatAvailable(b.searchFormat) {
			b.format, b.offset = b.searchFormat, b.searchOffset
		}
		return
	case "enter":
		b.searching = false
		if len(b.rows) == 0 {
			b.detail = false
		}
		return
	case "backspace":
		_, size := utf8.DecodeLastRuneInString(b.query)
		b.query = b.query[:len(b.query)-size]
	case "space":
		b.query += " "
	default:
		r, size := utf8.DecodeRuneInString(key)
		if size == 0 || size != len(key) || !unicode.IsPrint(r) {
			return
		}
		b.query += key
	}
	b.filter(previous)
}

func (b *toolBrowser) key(key string, width, height int) string {
	if b.searching {
		b.searchKey(key)
		return ""
	}
	switch key {
	case "q":
		return "quit"
	case "t":
		return "close"
	case "esc":
		if b.details {
			b.details = false
			b.offset = 0
			return ""
		}
		if narrowTools(width) && b.detail {
			b.detail = false
			return ""
		}
		return "close"
	case "R", "shift+r":
		return "refresh"
	}
	b.handleToolKey(key, width, height)
	return ""
}

func (b *toolBrowser) handleToolKey(key string, width, height int) {
	if b.defs == nil {
		return
	}
	if b.details {
		b.diagnosticsKey(key, width, height)
		return
	}
	narrow := narrowTools(width)
	showDetail := !narrow || b.detail
	if narrow && showDetail {
		switch key {
		case "/", "c", "m", "f":
			b.detail = false
		}
	}
	switch key {
	case "/":
		b.beginSearch()
	case "c":
		b.clearFilters()
	case "m":
		b.cycleSource()
	case "f":
		b.cycleState()
	case "i":
		if len(b.defs.Details) > 0 {
			b.details = true
			b.offset = 0
		}
	case "s":
		if showDetail {
			b.toggleFormat("definition")
		}
	case "r":
		if showDetail {
			b.toggleFormat("catalogue")
		}
	case "enter":
		if narrowTools(width) && len(b.rows) > 0 {
			b.detail = true
		}
	case "j":
		b.selectRow(1)
	case "k":
		b.selectRow(-1)
	case "up", "down", "pgup", "pgdown":
		b.scrollByKey(key, width, height, showDetail)
	default:
		return
	}
	b.notice = ""
	if len(b.rows) == 0 {
		b.detail = false
	}
}

func (b *toolBrowser) diagnosticsKey(key string, width, height int) {
	switch key {
	case "i":
		b.details = false
		b.offset = 0
	case "up", "down", "pgup", "pgdown":
		b.scrollByKey(key, width, height, true)
	}
}

func (b *toolBrowser) scrollByKey(key string, width, height int, showDetail bool) {
	delta := 1
	if key == "pgup" || key == "pgdown" {
		delta = max(1, b.toolBodyHeight(width, height))
	}
	if key == "up" || key == "pgup" {
		delta = -delta
	}
	if showDetail {
		if b.details || len(b.rows) > 0 {
			// The renderer clamps the upper bound to the actual detail contents.
			b.offset = max(0, b.offset+delta)
		}
	} else {
		b.selectRow(delta)
	}
}
