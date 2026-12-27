package inspector

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestToolDetailFormats(t *testing.T) {
	defs := inspect.BuildDefinitions("detail-test", nil, &core.ToolCatalogue{
		Basis: "last_plan",
		Entries: []core.CatalogueEntry{{
			Spec: core.ToolSpec{
				Name:        "docs__search_issues_2",
				Description: "Search the issue tracker.\nOnly visible issues are returned.",
				Schema: map[string]any{
					"type":     "object",
					"required": []string{"query"},
					"properties": map[string]any{
						"limit": map[string]any{"type": "integer", "default": 10, "minimum": 1, "maximum": 100},
						"query": map[string]any{"type": "string", "description": "Search expression", "minLength": 1},
						"scope": map[string]any{"type": "string", "enum": []string{"open", "closed"}},
						"sort": map[string]any{"anyOf": []map[string]any{
							{"type": "array", "items": map[string]any{"type": "string"}}, {"type": "null"},
						}},
					},
				},
			},
			Server: "docs", OriginalName: "search_issues", Namespace: "native_docs", ChildName: "find",
			State: "deferred", Delivery: "catalogue", Reason: "Not selected by the last plan",
			OutputSchema: map[string]any{"type": "object"},
			Annotations:  map[string]any{"readOnlyHint": true},
		}},
	})
	row := defs.Rows[0]
	parameters := detailText(defs, row, "parameters")
	assertDetailContains(t, parameters,
		"docs__search_issues_2", "MCP / docs / search_issues", "Native identity: native_docs/find",
		"State: Deferred", "Delivery: Catalogue only", "Reason: Not selected by the last plan",
		"Inspecting this tool won't activate it.", "Search the issue tracker.\nOnly visible issues are returned.",
		"query · required · string", "Search expression", "minLength: 1", "limit · optional · integer",
		"default: 10", "minimum: 1", "maximum: 100", `enum: ["open","closed"]`, "See Definition JSON (s)")
	if strings.Index(parameters, "query · required") > strings.Index(parameters, "limit · optional") {
		t.Fatalf("required parameter followed an optional parameter:\n%s", parameters)
	}
	definition := detailText(defs, row, "definition")
	assertDetailContains(t, definition, "Definition JSON", "not a wire capture", "{\n  \"name\":", `"schema": {`, `"anyOf": [`, `"items": {`)
	catalogue := detailText(defs, row, "catalogue")
	assertDetailContains(t, catalogue, "MCP catalogue", `"input_schema": {`, `"output_schema": {`, `"readOnlyHint": true`)
	if strings.Contains(definition, `"output_schema"`) || strings.Contains(parameters, `"anyOf"`) {
		t.Fatal("renderer mixed the selected formats")
	}
}

func TestToolDetailSchemaAvailability(t *testing.T) {
	tests := []struct {
		name   string
		schema map[string]any
		want   string
	}{
		{name: "missing", want: "Parameter schema unavailable"},
		{name: "unconstrained", schema: map[string]any{}, want: "schema may allow other input"},
		{name: "closed object", schema: map[string]any{"type": "object", "additionalProperties": false}, want: "No parameters declared"},
		{name: "malformed", schema: map[string]any{"properties": []string{"query"}}, want: "Invalid or incomplete property definitions"},
		{name: "union", schema: map[string]any{"oneOf": []any{true, false}}, want: "See Definition JSON (s)"},
		{name: "reference", schema: map[string]any{"$ref": "#/$defs/filter"}, want: "See Definition JSON (s)"},
		{name: "oversize", schema: map[string]any{"description": strings.Repeat("a", inspect.MaxBodyBytes)}, want: "too large to display in full"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			defs := inspect.BuildDefinitions("detail-test", []core.ToolSpec{{Name: "tool", Schema: tt.schema}}, nil)
			text := detailText(defs, defs.Rows[0], "parameters")
			assertDetailContains(t, text, "Local · Runtime definition", tt.want)
			if strings.Contains(text, "State:") || strings.Contains(text, strings.Repeat("a", 50)) {
				t.Fatalf("unexpected text in local parameter display:\n%s", text)
			}
		})
	}
	pending := inspect.Definition{Name: "tool", Source: "mcp", State: "pending_reload", Delivery: "unknown"}
	assertDetailContains(t, detailText(nil, pending, "parameters"), "State: Pending reload", "Body unavailable; tool is pending reload.")
	assertDetailContains(t, detailText(&inspect.Definitions{}, inspect.Definition{BlockID: "stale"}, "definition"), "Body unavailable in this snapshot")
}

func TestToolDetailSafeWrapping(t *testing.T) {
	defs := inspect.BuildDefinitions("detail-test", []core.ToolSpec{{
		Name:        "tool\x1b[?25l\nname",
		Description: "**plain**\x1b]8;;https://hidden.invalid\a description\u202e\t" + strings.Repeat("界", 30),
		Schema: map[string]any{
			"properties": map[string]any{
				"query\r\u009b2J": map[string]any{"description": "A safe\x07 description", "default": "a\u0085b"},
			},
		},
	}}, nil)
	row := defs.Rows[0]
	assertDetailContains(t, detailText(defs, row, "parameters"), "tool name", "**plain** description", "query · optional", "A safe description", `default: "a\u0085b"`)
	for _, format := range []string{"parameters", "definition"} {
		for _, line := range toolDetailLines(defs, row, format, 21, ui.DefaultStyles()) {
			if ansi.StringWidth(line) > 21 || strings.ContainsAny(line, "\r\t\a\u0085\u009b\u202e") || strings.Contains(line, "\x1b[?25l") || strings.Contains(line, "\x1b]") {
				t.Fatalf("%s detail emitted an unsafe or overly wide line: %q", format, line)
			}
		}
	}
}

func detailText(defs *inspect.Definitions, row inspect.Definition, format string) string {
	return ansi.Strip(strings.Join(toolDetailLines(defs, row, format, 100, ui.DefaultStyles()), "\n"))
}

func assertDetailContains(t *testing.T, text string, expected ...string) {
	t.Helper()
	for _, want := range expected {
		if !strings.Contains(text, want) {
			t.Errorf("detail did not contain %q:\n%s", want, text)
		}
	}
}
