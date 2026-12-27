package inspect

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"unicode/utf8"

	"github.com/term-llm/term-llm/internal/llm/core"
)

const definitionBodyPrefix = "runtime.definition."

// BuildDefinitions projects already authorized metadata and schemas without
// consulting the planner or registry. Its JSON representation is an index only.
func BuildDefinitions(sessionID string, local []core.ToolSpec, catalogue *core.ToolCatalogue) *Definitions {
	defs := &Definitions{Basis: "local", Rows: []Definition{}, bodies: make(map[string]Body)}
	byID := make(map[string]definitionCandidate, len(local))
	for _, spec := range local {
		addDefinitionCandidate(byID, sessionID, spec, Definition{Source: "local"}, nil)
	}
	if catalogue != nil {
		defs.Basis = catalogue.Basis
		if defs.Basis == "" {
			defs.Basis = "no_plan"
		}
		defs.NativeSearch = catalogue.NativeSearch
		defs.Servers = sortedDefinitionServers(catalogue.Servers)
		if catalogue.Search != nil {
			addDefinitionCandidate(byID, sessionID, *catalogue.Search, Definition{Source: "helper"}, nil)
		}
		for _, entry := range catalogue.Entries {
			addDefinitionCandidate(byID, sessionID, entry.Spec, Definition{
				Source: "mcp", Server: entry.Server, OriginalName: entry.OriginalName,
				Namespace: entry.Namespace, ChildName: entry.ChildName,
				State: entry.State, Delivery: entry.Delivery, Reason: entry.Reason,
				EstimatedTokens: entry.EstimatedTokens,
			}, &entry)
		}
	}

	candidates := make([]definitionCandidate, 0, len(byID))
	for _, candidate := range byID {
		candidates = append(candidates, candidate)
	}
	slices.SortFunc(candidates, func(a, b definitionCandidate) int {
		// Put MCP servers together, followed by the local tools and helpers.
		if (a.row.Source == "mcp") != (b.row.Source == "mcp") {
			return cmp.Compare(b.row.Source, a.row.Source)
		}
		return cmp.Or(cmp.Compare(a.row.Server, b.row.Server), cmp.Compare(a.row.Name, b.row.Name), cmp.Compare(a.row.ID, b.row.ID))
	})
	rowHashes := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		defs.Rows = append(defs.Rows, candidate.row)
		rowHashes = append(rowHashes, candidate.hash)
	}
	defs.Details = definitionDetails(catalogue, defs.Rows)
	defs.SnapshotID = definitionMetadataHash(struct {
		SessionID, Basis string
		NativeSearch     bool
		Servers          []core.CatalogueServer
		Details          []StatRow
		RowHashes        []string
	}{sessionID, defs.Basis, defs.NativeSearch, defs.Servers, defs.Details, rowHashes})
	for i, candidate := range candidates {
		row := &defs.Rows[i]
		row.BlockID = defs.addDefinitionBody(row.ID, "definition", candidate.definition)
		row.CatalogueID = defs.addDefinitionBody(row.ID, "catalogue", candidate.catalogue)
	}
	return defs
}

// Body resolves only references belonging to this snapshot and applies the same
// per-body bound as Document.ResolveBodies.
func (defs *Definitions) Body(id string) (Body, bool) {
	if defs == nil {
		return Body{}, false
	}
	body, ok := defs.bodies[id]
	if ok && !body.Truncated {
		body.Text = prettyDefinitionJSON(body.Text)
		body.TotalBytes = len(body.Text)
	}
	return body, ok
}

type definitionCandidate struct {
	row        Definition
	definition definitionBody
	catalogue  definitionBody
	hash       string
}

func addDefinitionCandidate(byID map[string]definitionCandidate, sessionID string, spec core.ToolSpec, row Definition, entry *core.CatalogueEntry) {
	if spec.Name == "" {
		return
	}
	row.Name, row.Description = spec.Name, spec.Description
	if spec.Namespace != nil {
		if row.Namespace == "" {
			row.Namespace = spec.Namespace.Name
		}
		if row.ChildName == "" {
			row.ChildName = spec.Namespace.ChildName
		}
	}
	// State and delivery can change without changing the selected row's identity.
	row.ID = definitionMetadataHash([5]string{sessionID, row.Source, row.Server, row.OriginalName, row.Name})
	input := definitionSchemaJSON(spec.Schema)
	row.SchemaBytes = len(input)
	candidate := definitionCandidate{row: row}
	if input != nil {
		candidate.definition = encodeDefinitionBody(struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Schema      json.RawMessage `json:"schema"`
		}{row.Name, row.Description, input})
	}
	if entry != nil {
		candidate.catalogue = encodeCatalogueBody(row, entry, input)
	}
	candidate.hash = definitionMetadataHash(struct {
		Row                           Definition
		DefinitionHash, CatalogueHash string
	}{row, candidate.definition.hash, candidate.catalogue.hash})
	old, exists := byID[row.ID]
	// Prefer an available input schema when overlapping records disagree; break
	// all other ties consistently rather than relying on input order.
	if !exists || (row.SchemaBytes > 0 && old.row.SchemaBytes == 0) ||
		((row.SchemaBytes > 0) == (old.row.SchemaBytes > 0) && candidate.hash < old.hash) {
		byID[row.ID] = candidate
	}
}

func encodeCatalogueBody(row Definition, entry *core.CatalogueEntry, input json.RawMessage) definitionBody {
	output := entry.OutputSchema
	if output == nil {
		output = entry.Spec.OutputSchema
	}
	// The planner supplies safe normalized annotations, never raw MCP metadata.
	annotations, _ := json.Marshal(entry.Annotations)
	if string(annotations) == "null" {
		annotations = nil
	}
	return encodeDefinitionBody(struct {
		Server       string          `json:"server"`
		OriginalName string          `json:"original_name"`
		Name         string          `json:"name"`
		Namespace    string          `json:"namespace,omitempty"`
		ChildName    string          `json:"child_name,omitempty"`
		InputSchema  json.RawMessage `json:"input_schema,omitempty"`
		OutputSchema json.RawMessage `json:"output_schema,omitempty"`
		Annotations  json.RawMessage `json:"annotations,omitempty"`
	}{row.Server, row.OriginalName, row.Name, row.Namespace, row.ChildName, input, definitionSchemaJSON(output), annotations})
}

func definitionSchemaJSON(schema map[string]any) json.RawMessage {
	if schema == nil {
		return nil
	}
	encoded, err := json.Marshal(schema)
	if err != nil {
		return nil
	}
	return encoded
}

func sortedDefinitionServers(servers []core.CatalogueServer) []core.CatalogueServer {
	sorted := slices.Clone(servers)
	slices.SortFunc(sorted, func(a, b core.CatalogueServer) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Status, b.Status))
	})
	return slices.CompactFunc(sorted, func(a, b core.CatalogueServer) bool { return a.Name == b.Name })
}

type definitionBody struct {
	text, hash string
	totalBytes int
}

func encodeDefinitionBody(value any) definitionBody {
	encoded, err := json.Marshal(value)
	if err != nil {
		return definitionBody{}
	}
	// Hash all content before truncating, even if only the suffix changed. Copy
	// only the bounded prefix so the snapshot doesn't retain the encoded buffer.
	prefix := string(encoded[:min(len(encoded), MaxBodyBytes+utf8.UTFMax)])
	return definitionBody{TruncateUTF8(prefix, MaxBodyBytes), definitionHash(encoded), len(encoded)}
}

func (defs *Definitions) addDefinitionBody(rowID, format string, body definitionBody) string {
	if body.hash == "" {
		return ""
	}
	id := definitionBodyPrefix + definitionMetadataHash([4]string{defs.SnapshotID, rowID, format, body.hash})
	defs.bodies[id] = Body{ID: id, Format: "json", Text: body.text, TotalBytes: body.totalBytes, Truncated: len(body.text) < body.totalBytes}
	return id
}

func definitionMetadataHash(value any) string {
	// Internal metadata structs contain only JSON-serializable fields.
	encoded, _ := json.Marshal(value)
	return definitionHash(encoded)
}

func definitionHash(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// JSON is already validated and bounded, but indentation alone can amplify a
// deeply nested body. Limit the additional whitespace before calling Indent.
func prettyDefinitionJSON(text string) string {
	if definitionIndentFits(text) {
		var formatted bytes.Buffer
		if json.Indent(&formatted, []byte(text), "", "  ") == nil {
			text = formatted.String()
		}
	}
	return text
}

func definitionIndentFits(text string) bool {
	remaining, depth := MaxBodyBytes-len(text), 0
	quoted, escaped := false, false
	for i := range len(text) {
		c := text[i]
		if quoted {
			quoted, escaped = c != '"' || escaped, c == '\\' && !escaped
			continue
		}
		switch c {
		case '"':
			quoted = true
		case '{', '[':
			depth++
			remaining -= 2*depth + 1
		case '}', ']':
			depth--
			remaining -= 2*depth + 1
		case ',':
			remaining -= 2*depth + 1
		case ':':
			remaining--
		}
		if remaining < 0 {
			return false
		}
	}
	return true
}
