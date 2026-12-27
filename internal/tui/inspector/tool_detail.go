package inspector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/terminaltext"
	"github.com/term-llm/term-llm/internal/ui"
)

func toolDetailLines(defs *inspect.Definitions, row inspect.Definition, format string, width int, styles *ui.Styles) []string {
	var out []string
	heading := lipgloss.NewStyle().Bold(true)
	if styles != nil {
		heading = heading.Foreground(styles.Theme().Primary)
	}
	add := func(text string, title, jsonLayout bool) {
		for _, line := range strings.Split(toolDetailSafe(text), "\n") {
			if jsonLayout {
				line = ansi.Hardwrap(line, max(1, width), true)
			} else {
				line = ansi.Wrap(line, max(1, width), "")
			}
			for _, wrapped := range strings.Split(line, "\n") {
				wrapped = ansi.Truncate(wrapped, max(1, width), "")
				if title {
					wrapped = heading.Render(wrapped)
				}
				out = append(out, wrapped)
			}
		}
	}
	add(toolDetailIdentity(row.Name), true, false)
	for _, line := range toolDetailMetadata(row) {
		add(line, false, false)
	}
	if strings.TrimSpace(terminaltext.Sanitize(row.Description)) != "" {
		add("\n"+row.Description, false, false)
	}

	title, ref := "Parameters", row.BlockID
	switch format {
	case "definition":
		title = "Definition JSON"
	case "catalogue":
		title, ref = "MCP catalogue", row.CatalogueID
	}
	add("\n"+title, true, false)
	body, problem := toolDetailBody(defs, row, ref, title)
	switch {
	case problem != "":
		add(problem, false, false)
	case title == "Parameters":
		for _, line := range toolParameterLines(body.Text) {
			add(line, false, false)
		}
	default:
		add("Normalized snapshot, not a wire capture.", false, false)
		add(toolDetailJSONText(body.Text), false, true)
	}
	return out
}

func toolDetailSafe(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, strings.ReplaceAll(terminaltext.Sanitize(text), "\t", "  "))
}

func toolDetailIdentity(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(toolDetailSafe(text), "\n", " "))
}

func toolDetailMetadata(row inspect.Definition) []string {
	var lines []string
	switch row.Source {
	case "mcp":
		identity := "MCP"
		for _, part := range []string{row.Server, row.OriginalName} {
			if part != "" {
				identity += " / " + toolDetailIdentity(part)
			}
		}
		lines = append(lines, identity)
	case "helper":
		lines = append(lines, "Local · Discovery helper")
	default:
		lines = append(lines, "Local · Runtime definition")
	}
	if row.Namespace != row.Server || row.ChildName != row.OriginalName {
		identity := row.Namespace
		if row.ChildName != "" {
			if identity != "" {
				identity += "/"
			}
			identity += row.ChildName
		}
		if identity != "" {
			lines = append(lines, "Native identity: "+toolDetailIdentity(identity))
		}
	}
	if row.State != "" {
		lines = append(lines, "State: "+inspect.StateLabel(row.State))
	}
	if row.Delivery != "" {
		lines = append(lines, "Delivery: "+inspect.DeliveryLabel(row.Delivery))
	}
	if row.SchemaBytes > 0 {
		size := fmt.Sprintf("Schema: %d bytes", row.SchemaBytes)
		if row.EstimatedTokens > 0 {
			size += fmt.Sprintf(" · ~%d tokens", row.EstimatedTokens)
		}
		lines = append(lines, size)
	}
	if row.Reason != "" {
		lines = append(lines, "Reason: "+toolDetailIdentity(row.Reason))
	}
	if row.State == "deferred" {
		lines = append(lines, "Inspecting this tool won't activate it.")
	}
	return lines
}

func toolDetailBody(defs *inspect.Definitions, row inspect.Definition, ref, title string) (inspect.Body, string) {
	if defs != nil && ref != "" {
		if body, ok := defs.Body(ref); ok {
			switch {
			case body.Truncated || len(body.Text) > inspect.MaxBodyBytes || body.TotalBytes > inspect.MaxBodyBytes:
				return inspect.Body{}, "Body is too large to display in full."
			case !json.Valid([]byte(body.Text)):
				return inspect.Body{}, "Invalid JSON in this snapshot."
			default:
				return body, ""
			}
		}
		return inspect.Body{}, "Body unavailable in this snapshot. Press R to reread."
	}
	switch {
	case row.State == "pending_reload":
		return inspect.Body{}, "Body unavailable; tool is pending reload."
	case title == "Parameters":
		return inspect.Body{}, "Parameter schema unavailable."
	default:
		return inspect.Body{}, title + " unavailable."
	}
}

const toolParameterJSON = "See Definition JSON (s) for the complete schema."

type toolSchemaObject map[string]json.RawMessage

// toolParameterLines describes direct properties of a simple object schema. It
// never flattens compositions, conditional properties, or references, which
// might change which names are required or allowed in ways the list can't show.
func toolParameterLines(body string) []string {
	var definition struct{ Schema json.RawMessage }
	if err := json.Unmarshal([]byte(body), &definition); err != nil {
		return []string{"Invalid parameter schema.", toolParameterJSON}
	}
	if len(definition.Schema) == 0 || string(definition.Schema) == "null" {
		return []string{"Parameter schema unavailable.", toolParameterJSON}
	}
	if value := string(definition.Schema); value == "true" || value == "false" {
		return []string{"This schema is a boolean, not a list of named parameters.", toolParameterJSON}
	}
	var root toolSchemaObject
	if err := json.Unmarshal(definition.Schema, &root); err != nil {
		return []string{"Invalid parameter schema.", toolParameterJSON}
	}
	for key := range root {
		switch key {
		case "$schema", "$id", "$comment", "title", "description", "type", "properties", "required",
			"additionalProperties", "minProperties", "maxProperties", "default", "examples":
		default:
			return []string{"This schema cannot be summarized as a simple parameter list.", toolParameterJSON}
		}
	}
	if typ := string(root["type"]); typ != "" && typ != `"object"` {
		return []string{"This schema does not describe a simple object.", toolParameterJSON}
	}
	properties, required, ok := toolParameterFields(root)
	if !ok {
		return []string{"Invalid or incomplete property definitions.", toolParameterJSON}
	}
	if len(properties) == 0 {
		if string(root["type"]) == `"object"` && string(root["additionalProperties"]) == "false" {
			return []string{"No parameters declared; additional properties are not allowed.", toolParameterJSON}
		}
		return []string{"No named properties declared; the schema may allow other input.", toolParameterJSON}
	}
	return toolParameterPropertyLines(root, properties, required)
}

func toolParameterFields(root toolSchemaObject) (toolSchemaObject, map[string]bool, bool) {
	var properties toolSchemaObject
	if raw, ok := root["properties"]; ok {
		if err := json.Unmarshal(raw, &properties); err != nil || properties == nil {
			return nil, nil, false
		}
	}
	var names []string
	if raw, ok := root["required"]; ok {
		if err := json.Unmarshal(raw, &names); err != nil || names == nil {
			return nil, nil, false
		}
	}
	required := make(map[string]bool, len(names))
	for _, name := range names {
		if _, listed := properties[name]; !listed {
			return nil, nil, false
		}
		required[name] = true
	}
	return properties, required, true
}

func toolParameterPropertyLines(root, properties toolSchemaObject, required map[string]bool) []string {
	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if required[names[i]] != required[names[j]] {
			return required[names[i]]
		}
		return names[i] < names[j]
	})
	var lines []string
	for _, name := range names {
		lines = append(lines, toolParameterProperty(name, properties[name], required[name])...)
	}
	return append(append(lines, toolParameterConstraints(root, toolObjectConstraints)...), toolParameterJSON)
}

func toolParameterProperty(name string, raw json.RawMessage, required bool) []string {
	presence := "optional"
	if required {
		presence = "required"
	}
	label := toolDetailIdentity(name) + " · " + presence
	var property toolSchemaObject
	if err := json.Unmarshal(raw, &property); err != nil || property == nil {
		return []string{label + " · see JSON schema"}
	}
	if typ := toolParameterType(property["type"]); typ != "" {
		label += " · " + typ
	}
	lines := []string{label}
	var desc string
	if json.Unmarshal(property["description"], &desc) == nil && strings.TrimSpace(desc) != "" {
		lines = append(lines, "  "+desc)
	}
	return append(lines, toolParameterConstraints(property, toolFieldConstraints)...)
}

func toolParameterType(raw json.RawMessage) string {
	var typ string
	if json.Unmarshal(raw, &typ) == nil && typ != "" {
		return toolDetailIdentity(typ)
	}
	var types []string
	if json.Unmarshal(raw, &types) == nil {
		return toolDetailIdentity(strings.Join(types, " | "))
	}
	return ""
}

var toolObjectConstraints = []string{"default", "minProperties", "maxProperties", "additionalProperties"}
var toolFieldConstraints = append([]string{
	"enum", "const", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minLength", "maxLength", "pattern", "format", "minItems", "maxItems", "uniqueItems",
}, toolObjectConstraints...)

func toolParameterConstraints(schema toolSchemaObject, keys []string) []string {
	var lines []string
	for _, key := range keys {
		if value, ok := schema[key]; ok {
			text := "see Definition JSON"
			if len(value) <= 256 {
				var compact bytes.Buffer
				if json.Compact(&compact, value) == nil {
					text = toolDetailJSONText(compact.String())
				}
			}
			lines = append(lines, "  "+key+": "+text)
		}
	}
	return lines
}

// Keep literal controls visible in JSON strings without altering their value.
func toolDetailJSONText(text string) string {
	var out strings.Builder
	for _, r := range text {
		if (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') || unicode.Is(unicode.Bidi_Control, r) {
			fmt.Fprintf(&out, `\u%04x`, r)
		} else {
			out.WriteRune(r)
		}
	}
	return strings.ReplaceAll(out.String(), "\t", "  ")
}
