package inspect

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestDefinitionProjectionHeaderAndBodies(t *testing.T) {
	var local []core.ToolSpec
	for i := range 8 {
		// A double underscore is not evidence of MCP provenance.
		local = append(local, projectionSpec(fmt.Sprintf("local__%d", i), "local_schema_only"))
	}
	catalogue := &core.ToolCatalogue{
		Basis: "last_plan",
		Servers: []core.CatalogueServer{
			{Name: "github"}, {Name: "linear"}, {Name: "docs"},
		},
		Entries: []core.CatalogueEntry{
			projectionEntry("github", "search_issues", "github__search_issues", "active", "direct"),
			projectionEntry("github", "get_issue", "github__get_issue", "pinned", "direct"),
			projectionEntry("github", "create_issue", "github__create_issue", "deferred", "catalogue"),
			projectionEntry("linear", "search_issues", "linear__search_issues_2", "deferred", "catalogue"),
			projectionEntry("linear", "get_issue", "linear__get_issue", "active", "direct"),
			projectionEntry("docs", "search", "docs__search", "deferred", "catalogue"),
			projectionEntry("docs", "read", "docs__read", "deferred", "catalogue"),
		},
	}
	entry := &catalogue.Entries[3]
	entry.Namespace, entry.ChildName = "linear_tools", "search_by_text"
	entry.Reason = "Not selected by the last plan"
	entry.OutputSchema = map[string]any{"type": "object", "description": "catalogue_output_only"}

	doc, defs := projectDefinitions(t, "session", 17, local, catalogue)
	if defs.Basis != "last_plan" || defs.SnapshotID == "" || len(defs.Rows) != 15 || len(defs.Servers) != 3 {
		t.Fatalf("unexpected definitions header: basis=%q snapshot=%q rows=%d servers=%d", defs.Basis, defs.SnapshotID, len(defs.Rows), len(defs.Servers))
	}
	counts := make(map[string]int)
	for _, row := range defs.Rows {
		counts[row.State]++
	}
	if counts[""] != 8 || counts["pinned"] != 1 || counts["active"] != 2 || counts["deferred"] != 4 {
		t.Fatalf("state counts = %v", counts)
	}
	localRow := projectionRow(t, defs, "", local[0].Name)
	if localRow.Source != "local" || localRow.Delivery != "" || localRow.CatalogueID != "" {
		t.Fatalf("local definition advertised MCP metadata: %+v", localRow)
	}
	linear := projectionRow(t, defs, entry.Server, entry.Spec.Name)
	github := projectionRow(t, defs, "github", "github__search_issues")
	if linear.Source != "mcp" || linear.ID == "" || linear.ID == github.ID || linear.OriginalName != github.OriginalName || linear.OriginalName != entry.OriginalName ||
		linear.Namespace != entry.Namespace || linear.ChildName != entry.ChildName || linear.State != entry.State || linear.Delivery != entry.Delivery || linear.Reason != entry.Reason || linear.SchemaBytes == 0 {
		t.Fatalf("MCP provenance lost or conflated: linear=%+v github=%+v", linear, github)
	}
	bodyID := regexp.MustCompile(`^runtime\.definition\.[0-9a-f]{64}$`)
	if !bodyID.MatchString(linear.BlockID) || !bodyID.MatchString(linear.CatalogueID) || linear.BlockID == linear.CatalogueID {
		t.Fatalf("expected distinct definition/catalogue references: %q / %q", linear.BlockID, linear.CatalogueID)
	}
	assertNoProjectionSchemas(t, doc, `"schema":`, "local_schema_only", "catalogue_output_only", entry.Spec.Name+"_schema_only")

	definition := resolveProjectionBody(t, doc, linear.BlockID)
	var decoded struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Schema      map[string]any `json:"schema"`
	}
	must.NoErr(t, json.Unmarshal([]byte(definition.Text), &decoded))
	if decoded.Name != entry.Spec.Name || decoded.Description != entry.Spec.Description || decoded.Schema["description"] != entry.Spec.Schema["description"] || strings.Contains(definition.Text, "catalogue_output_only") {
		t.Fatalf("unexpected normalized definition: %s", definition.Text)
	}
	mcpBody := resolveProjectionBody(t, doc, linear.CatalogueID)
	var mcp struct {
		Server       string         `json:"server"`
		OriginalName string         `json:"original_name"`
		InputSchema  map[string]any `json:"input_schema"`
		OutputSchema map[string]any `json:"output_schema"`
	}
	must.NoErr(t, json.Unmarshal([]byte(mcpBody.Text), &mcp))
	if mcp.Server != entry.Server || mcp.OriginalName != entry.OriginalName || mcp.InputSchema["description"] != entry.Spec.Schema["description"] || mcp.OutputSchema["description"] != "catalogue_output_only" {
		t.Fatalf("unexpected MCP catalogue body: %s", mcpBody.Text)
	}
}

func TestDefinitionProjectionReorderAndTranscriptRevision(t *testing.T) {
	local := []core.ToolSpec{projectionSpec("read", "read_argument"), projectionSpec("write", "write_argument")}
	catalogue := &core.ToolCatalogue{Basis: "last_plan", Entries: []core.CatalogueEntry{
		projectionEntry("one", "lookup", "one__lookup", "active", "direct"),
		projectionEntry("two", "lookup", "two__lookup", "deferred", "catalogue"),
	}}
	before, defs := projectDefinitions(t, "session", 10, local, catalogue)
	slices.Reverse(local)
	slices.Reverse(catalogue.Entries)
	after, reordered := projectDefinitions(t, "session", 11, local, catalogue)
	if reordered.SnapshotID != defs.SnapshotID {
		t.Fatalf("reorder or transcript revision changed definition snapshot: %q -> %q", defs.SnapshotID, reordered.SnapshotID)
	}
	for _, row := range defs.Rows {
		other := projectionRow(t, reordered, row.Server, row.Name)
		if other.ID != row.ID || other.BlockID != row.BlockID || other.CatalogueID != row.CatalogueID {
			t.Fatalf("reorder changed definition identity for %s: before=%+v after=%+v", row.Name, row, other)
		}
		for _, id := range []string{row.BlockID, row.CatalogueID} {
			if id == "" {
				continue
			}
			want := resolveProjectionBody(t, before, id)
			got := resolveProjectionBody(t, after, id)
			if got.Text != want.Text {
				t.Fatalf("reference %q changed bodies after reorder", id)
			}
		}
	}
}

func TestDefinitionProjectionRejectsStaleReferences(t *testing.T) {
	original := projectionEntry("one", "lookup", "one__lookup", "active", "direct")
	original.Spec = projectionSpec(original.Spec.Name, "old_argument")
	remaining := projectionEntry("two", "lookup", "two__lookup", "deferred", "catalogue")
	catalogue := &core.ToolCatalogue{Basis: "last_plan", Entries: []core.CatalogueEntry{original, remaining}}
	before, defs := projectDefinitions(t, "session", 10, nil, catalogue)
	oldRow := projectionRow(t, defs, original.Server, original.Spec.Name)
	refs := []string{oldRow.BlockID, oldRow.CatalogueID}
	for _, id := range refs {
		resolveProjectionBody(t, before, id)
	}

	changed := original
	changed.Spec = projectionSpec(original.Spec.Name, "new_argument") // same name and schema size
	stale := original
	stale.State, stale.Delivery = "unknown", "unknown"
	reidentified := original
	reidentified.OriginalName = "different_identity" // same flat name and schema
	for _, tc := range []struct {
		name, sessionID, basis string
		entries                []core.CatalogueEntry
		current                core.CatalogueEntry
		sameIdentity           bool
	}{
		{"schema changed", "session", "last_plan", []core.CatalogueEntry{changed, remaining}, changed, true},
		{"stale planner evidence", "session", "stale", []core.CatalogueEntry{stale, remaining}, stale, true},
		{"MCP identity changed", "session", "last_plan", []core.CatalogueEntry{reidentified, remaining}, reidentified, false},
		{"another session", "other", "last_plan", catalogue.Entries, original, false},
		{"policy revoked access", "session", "last_plan", []core.CatalogueEntry{remaining}, remaining, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current, snapshot := projectDefinitions(t, tc.sessionID, 10, nil, &core.ToolCatalogue{Basis: tc.basis, Entries: tc.entries})
			if snapshot.Basis != tc.basis || snapshot.SnapshotID == defs.SnapshotID || len(snapshot.Rows) != len(tc.entries) {
				t.Fatalf("unexpected replacement snapshot: basis=%q snapshot=%q rows=%d", snapshot.Basis, snapshot.SnapshotID, len(snapshot.Rows))
			}
			result := current.ResolveBodies(refs)
			if len(result.Bodies) != 0 || len(result.Deferred) != 0 || !slices.Equal(result.Missing, refs) {
				t.Fatalf("old refs must be missing, not substituted: %+v", result)
			}
			row := projectionRow(t, snapshot, tc.current.Server, tc.current.Spec.Name)
			if tc.sessionID == before.SessionID && (row.ID == oldRow.ID) != tc.sameIdentity {
				t.Fatalf("row identity changed=%v, want unchanged=%v", row.ID != oldRow.ID, tc.sameIdentity)
			}
			if row.State != tc.current.State || row.Delivery != tc.current.Delivery {
				t.Fatalf("definition did not use current evidence: %+v", row)
			}
			body := resolveProjectionBody(t, current, row.BlockID)
			if !strings.Contains(body.Text, tc.current.Spec.Schema["description"].(string)) {
				t.Fatalf("replacement reference resolved the wrong schema: %s", body.Text)
			}
		})
	}
}

func TestDefinitionProjectionLargeIndex(t *testing.T) {
	const count = 520
	local := make([]core.ToolSpec, count)
	for i := range local {
		local[i] = projectionSpec(fmt.Sprintf("tool_%03d", i), fmt.Sprintf("schema_payload_%03d_", i)+strings.Repeat("z", 2048))
	}
	doc, defs := projectDefinitions(t, "session", 9, local, nil)
	if defs.Basis != "local" || len(defs.Rows) != count {
		t.Fatalf("large index: basis=%q rows=%d", defs.Basis, len(defs.Rows))
	}
	assertNoProjectionSchemas(t, doc, `"schema":`, "schema_payload_")
	row := projectionRow(t, defs, "", "tool_501")
	body := resolveProjectionBody(t, doc, row.BlockID)
	if !strings.Contains(body.Text, "schema_payload_501_") || strings.Contains(body.Text, "schema_payload_502_") {
		t.Fatalf("selected body didn't contain only the selected schema: %s", body.Text)
	}
}

func TestDefinitionProjectionMalformedAndOversizedSchemas(t *testing.T) {
	malformed := core.ToolSpec{Name: "malformed", Schema: map[string]any{"type": make(chan int)}}
	oversized := projectionSpec("oversized", strings.Repeat("世", MaxBodyBytes/3+128))
	valid := projectionSpec("valid", "valid_argument")
	doc, defs := projectDefinitions(t, "session", 0, []core.ToolSpec{malformed, oversized, valid}, nil)
	for _, name := range []string{malformed.Name, oversized.Name} {
		row := projectionRow(t, defs, "", name)
		if row.BlockID == "" {
			continue // Unavailable bodies can be omitted from the index.
		}
		got := doc.ResolveBodies([]string{row.BlockID})
		switch {
		case slices.Equal(got.Missing, []string{row.BlockID}) && len(got.Bodies) == 0 && len(got.Deferred) == 0:
			// An absent or rejected body keeps the row usable.
		case name == oversized.Name && len(got.Bodies) == 1 && len(got.Missing) == 0 && len(got.Deferred) == 0:
			body := got.Bodies[0]
			if !body.Truncated || len(body.Text) > MaxBodyBytes || body.TotalBytes <= MaxBodyBytes || !utf8.ValidString(body.Text) {
				t.Fatalf("oversized body reported as complete or unbounded: truncated=%v bytes=%d total=%d", body.Truncated, len(body.Text), body.TotalBytes)
			}
		default:
			t.Fatalf("%s schema unexpectedly resolved: bodies=%d missing=%v deferred=%v", name, len(got.Bodies), got.Missing, got.Deferred)
		}
	}
	assertNoProjectionSchemas(t, doc, `"schema":`, "valid_argument", strings.Repeat("世", 10))
	if body := resolveProjectionBody(t, doc, projectionRow(t, defs, "", valid.Name).BlockID); !strings.Contains(body.Text, "valid_argument") {
		t.Fatalf("invalid sibling schemas affected valid body: %s", body.Text)
	}
}

func projectionSpec(name, schemaMarker string) core.ToolSpec {
	return core.ToolSpec{Name: name, Description: "Inspect " + name, Schema: map[string]any{"type": "object", "description": schemaMarker}}
}

func projectionEntry(server, child, flat, state, delivery string) core.CatalogueEntry {
	return core.CatalogueEntry{Server: server, OriginalName: child, Spec: projectionSpec(flat, flat+"_schema_only"), State: state, Delivery: delivery}
}

func projectDefinitions(t *testing.T, sessionID string, rev int64, local []core.ToolSpec, catalogue *core.ToolCatalogue) (*Document, *Definitions) {
	t.Helper()
	d := Project(nil, Options{SessionID: sessionID, TranscriptRev: rev, Runtime: RuntimeOptions{
		Loaded: true, Definitions: BuildDefinitions(sessionID, local, catalogue),
	}})
	if d.Header.Runtime.Definitions == nil {
		t.Fatal("loaded runtime is missing definitions in its header")
	}
	return d, d.Header.Runtime.Definitions
}

func projectionRow(t *testing.T, defs *Definitions, server, name string) Definition {
	t.Helper()
	for _, row := range defs.Rows {
		if row.Server == server && row.Name == name {
			return row
		}
	}
	t.Fatalf("definition %q / %q not in header", server, name)
	return Definition{}
}

func resolveProjectionBody(t *testing.T, doc *Document, id string) Body {
	t.Helper()
	result := doc.ResolveBodies([]string{id})
	if id == "" || result.TranscriptRev != doc.TranscriptRev || len(result.Bodies) != 1 || len(result.Missing) != 0 || len(result.Deferred) != 0 {
		t.Fatalf("request for %q: rev=%d bodies=%d missing=%v deferred=%v", id, result.TranscriptRev, len(result.Bodies), result.Missing, result.Deferred)
	}
	body := result.Bodies[0]
	if body.ID != id || body.Format != "json" || body.Truncated || body.TotalBytes != len(body.Text) {
		t.Fatalf("expected complete JSON body for %q; got ID %q, format %q, truncated=%v, bytes=%d/%d", id, body.ID, body.Format, body.Truncated, len(body.Text), body.TotalBytes)
	}
	return body
}

func assertNoProjectionSchemas(t *testing.T, doc *Document, markers ...string) {
	t.Helper()
	data, err := json.Marshal(doc)
	must.NoErr(t, err)
	if !bytes.Contains(data, []byte(`"definitions":`)) {
		t.Fatal("definitions are missing from the wire document")
	}
	for _, marker := range markers {
		if bytes.Contains(data, []byte(marker)) {
			t.Fatalf("wire document embeds schema contents: %q", marker)
		}
	}
}

func TestToolDetailPrettyJSONBounds(t *testing.T) {
	// Valid but too deeply nested to indent within the display budget.
	deep := strings.Repeat("[", 900) + "0" + strings.Repeat("]", 900)
	if !json.Valid([]byte(deep)) || prettyDefinitionJSON(deep) != deep {
		t.Fatal("deep JSON should fall back to its complete compact representation")
	}
}
