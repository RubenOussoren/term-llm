package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/webtest"
	"github.com/term-llm/term-llm/internal/tools"
)

// Only cached reads are implemented; attempting a turn or a planner mutation
// would call an unimplemented method on the embedded nil planner.
type inspectDefinitionsPlanner struct {
	core.ToolSurfacePlanner
	read func(string) core.ToolCatalogue
}

func (p inspectDefinitionsPlanner) InspectCatalogue(id string) core.ToolCatalogue { return p.read(id) }
func (p inspectDefinitionsPlanner) ActiveToolSpecs(id string) []core.ToolSpec {
	var specs []core.ToolSpec
	for _, entry := range p.read(id).Entries {
		if entry.State == "active" || entry.State == "pinned" {
			specs = append(specs, entry.Spec)
		}
	}
	return specs
}

func requestInspectDefinitionBodies(t *testing.T, srv *serveServer, inspectPath string, ids ...string) inspect.BodiesResponse {
	t.Helper()
	rr := inspectRequest(srv, http.MethodGet, inspectPath+"/bodies?ids="+url.QueryEscape(strings.Join(ids, ",")))
	webtest.Status(t, rr, http.StatusOK)
	var got inspect.BodiesResponse
	must.NoErr(t, json.Unmarshal(rr.Body.Bytes(), &got))
	return got
}

func requireMissingInspectDefinitions(t *testing.T, srv *serveServer, path string, ids ...string) {
	t.Helper()
	got := requestInspectDefinitionBodies(t, srv, path, ids...)
	if len(got.Bodies) != 0 || len(got.Deferred) != 0 || !slices.Equal(got.Missing, ids) {
		t.Fatalf("unavailable refs %v returned %+v", ids, got)
	}
}

func inspectDefinitionByName(t *testing.T, defs *inspect.Definitions, name string) inspect.Definition {
	t.Helper()
	if defs != nil {
		for _, row := range defs.Rows {
			if row.Name == name {
				return row
			}
		}
	}
	t.Fatalf("definition %q missing from %+v", name, defs)
	return inspect.Definition{}
}

func definitionTestSchema(property string) map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{property: map[string]any{"type": "string"}}}
}

func TestServeInspectDefinitionBodies(t *testing.T) {
	srv, store, sess := newTranscriptHandlerServer(t)
	other := &session.Session{ID: "other-definitions", Provider: "mock", Model: "test"}
	must.NoErr(t, store.Create(t.Context(), other))

	const activeName, deferredName = "github__search_issues", "linear_issues__search_issues_2"
	const inputProperty, outputProperty = "only_in_input_schema", "only_in_output_schema"
	active := core.CatalogueEntry{Spec: core.ToolSpec{Name: activeName, Schema: definitionTestSchema("repo")}, Server: "github", OriginalName: "search_issues", State: "active", Delivery: "direct"}
	deferred := core.CatalogueEntry{
		Spec:   core.ToolSpec{Name: deferredName, Description: "Search Linear issues.", Schema: definitionTestSchema(inputProperty)},
		Server: "linear-issues", OriginalName: "search_issues", Namespace: "linear", ChildName: "search",
		State: "deferred", Delivery: "catalogue", Reason: "Catalogue only.", OutputSchema: definitionTestSchema(outputProperty),
	}
	catalogue := core.ToolCatalogue{
		Basis: "last_plan", Entries: []core.CatalogueEntry{active, deferred},
		Servers: []core.CatalogueServer{{Name: "github"}, {Name: "linear-issues"}, {Name: "docs", Status: "Starting"}},
	}
	rt := &serveRuntime{engine: engine.NewEngine(nil, nil)}
	approval := tools.NewApprovalManager(nil)
	approval.SetApprovalMode(tools.ModeYolo)
	rt.toolMgr = &tools.ToolManager{ApprovalMgr: approval}
	for _, name := range []string{"local_tool", tools.ManageWorkspaceToolName} {
		must.NoErr(t, rt.engine.RegisterTool(inspectRuntimeTestTool{spec: core.ToolSpec{Name: name, Schema: definitionTestSchema("local_arg")}}))
	}
	var requestedSession string
	rt.engine.SetToolSurfacePlanner(inspectDefinitionsPlanner{read: func(id string) core.ToolCatalogue {
		requestedSession = id
		if !rt.mu.TryLock() {
			t.Fatal("runtime lock held across catalogue read")
		}
		rt.mu.Unlock()
		// These sessions deliberately see identical catalogues: the body ref
		// must be session-bound even when the tool identity and schemas match.
		return catalogue
	}})
	rt.Touch()
	lastUsed := rt.LastUsed()
	srv.sessionMgr = &serveSessionManager{sessions: map[string]*serveRuntime{sess.ID: rt, other.ID: rt}}
	path := "/v1/sessions/" + sess.ID + "/inspect"
	list := inspectRequest(srv, http.MethodGet, path)
	doc := decodeInspect(t, list)
	runtime := doc.Header.Runtime
	defs := runtime.Definitions
	if doc.SchemaVersion != 1 || defs == nil || defs.Basis != "last_plan" || defs.SnapshotID == "" || len(defs.Rows) != 3 || len(defs.Servers) != 3 || requestedSession != sess.ID {
		t.Fatalf("listing: session=%q, definitions=%+v", requestedSession, defs)
	}
	if row := inspectDefinitionByName(t, defs, "local_tool"); row.Source != "local" || row.State != "" {
		t.Fatalf("local definition = %+v", row)
	}
	if row := inspectDefinitionByName(t, defs, activeName); row.Server != "github" || row.OriginalName != deferred.OriginalName || row.State != "active" || row.Delivery != "direct" {
		t.Fatalf("active definition = %+v", row)
	}
	row := inspectDefinitionByName(t, defs, deferredName)
	if row.Source != "mcp" || row.Server != deferred.Server || row.OriginalName != deferred.OriginalName || row.Namespace != deferred.Namespace || row.ChildName != deferred.ChildName || row.State != "deferred" || row.Delivery != "catalogue" || row.Reason != deferred.Reason || row.SchemaBytes <= 0 || row.BlockID == "" || row.CatalogueID == "" || row.BlockID == row.CatalogueID {
		t.Fatalf("deferred definition = %+v", row)
	}
	var legacyNames []string
	for _, tool := range runtime.Tools {
		legacyNames = append(legacyNames, tool.Name)
	}
	slices.Sort(legacyNames)
	if !slices.Equal(legacyNames, []string{activeName, "local_tool"}) {
		t.Fatalf("legacy active-only tools = %v", legacyNames)
	}
	for _, forbidden := range []string{inputProperty, outputProperty, "local_arg", tools.ManageWorkspaceToolName, `"schema":`, `"input_schema":`, `"output_schema":`} {
		if strings.Contains(list.Body.String(), forbidden) {
			t.Errorf("list leaked %q", forbidden)
		}
	}

	// Changing catalogue order or transcript revision must not invalidate refs.
	slices.Reverse(catalogue.Entries)
	slices.Reverse(catalogue.Servers)
	appendInspectMessage(t, store, sess.ID, core.UserText("new transcript turn"))
	got := requestInspectDefinitionBodies(t, srv, path, row.BlockID, row.CatalogueID)
	if got.TranscriptRev == doc.TranscriptRev || len(got.Missing) != 0 || len(got.Deferred) != 0 || len(got.Bodies) != 2 {
		t.Fatalf("body response after reordering and history update = %+v", got)
	}
	for _, want := range []struct {
		id     string
		fields map[string]any
	}{
		{row.BlockID, map[string]any{"name": deferredName, "description": deferred.Spec.Description, "schema": deferred.Spec.Schema}},
		{row.CatalogueID, map[string]any{"server": deferred.Server, "original_name": deferred.OriginalName, "input_schema": deferred.Spec.Schema, "output_schema": deferred.OutputSchema}},
	} {
		i := slices.IndexFunc(got.Bodies, func(body inspect.Body) bool { return body.ID == want.id })
		if i < 0 || got.Bodies[i].Format != "json" || got.Bodies[i].Truncated {
			t.Fatalf("missing complete JSON body %q in %+v", want.id, got)
		}
		var fields map[string]any
		must.NoErr(t, json.Unmarshal([]byte(got.Bodies[i].Text), &fields))
		for name, value := range want.fields {
			if !reflect.DeepEqual(fields[name], value) {
				t.Errorf("body %q field %s = %#v, want %#v", want.id, name, fields[name], value)
			}
		}
	}

	t.Run("other session", func(t *testing.T) {
		requireMissingInspectDefinitions(t, srv, "/v1/sessions/"+other.ID+"/inspect", row.BlockID, row.CatalogueID)
		if requestedSession != other.ID {
			t.Fatalf("planner read for %q, want %q", requestedSession, other.ID)
		}
	})
	t.Run("schema replaced under same name", func(t *testing.T) {
		updated := deferred
		updated.Spec.Schema = definitionTestSchema("replacement_arg")
		catalogue.Entries = []core.CatalogueEntry{updated, active}
		requireMissingInspectDefinitions(t, srv, path, row.BlockID, row.CatalogueID)
		newRow := inspectDefinitionByName(t, decodeInspect(t, inspectRequest(srv, http.MethodGet, path)).Header.Runtime.Definitions, deferredName)
		fresh := requestInspectDefinitionBodies(t, srv, path, newRow.BlockID)
		if len(fresh.Bodies) != 1 || !strings.Contains(fresh.Bodies[0].Text, "replacement_arg") {
			t.Fatalf("current body = %+v", fresh)
		}
	})
	t.Run("planner access revoked", func(t *testing.T) {
		catalogue.Entries = []core.CatalogueEntry{deferred, active}
		current := inspectDefinitionByName(t, decodeInspect(t, inspectRequest(srv, http.MethodGet, path)).Header.Runtime.Definitions, deferredName)
		catalogue.Entries, catalogue.Servers = []core.CatalogueEntry{active}, []core.CatalogueServer{{Name: "github"}}
		requireMissingInspectDefinitions(t, srv, path, current.BlockID, current.CatalogueID)
		rr := inspectRequest(srv, http.MethodGet, path)
		webtest.Status(t, rr, http.StatusOK)
		if strings.Contains(rr.Body.String(), deferred.Server) || strings.Contains(rr.Body.String(), deferredName) {
			t.Fatalf("revoked tool leaked into listing: %s", rr.Body.String())
		}
	})
	if !rt.LastUsed().Equal(lastUsed) {
		t.Fatal("definition reads renewed runtime TTL")
	}
}

func TestServeInspectDefinitionsDuringTurnAndAfterUnload(t *testing.T) {
	srv, store, sess := newTranscriptHandlerServer(t)
	appendInspectMessage(t, store, sess.ID, core.UserText("persisted question"))
	rt := &serveRuntime{engine: engine.NewEngine(nil, nil)}
	catalogueReads := 0
	rt.engine.SetToolSurfacePlanner(inspectDefinitionsPlanner{read: func(string) core.ToolCatalogue {
		catalogueReads++
		return core.ToolCatalogue{Basis: "no_plan", Entries: []core.CatalogueEntry{
			{Spec: core.ToolSpec{Name: "docs__lookup", Schema: definitionTestSchema("q")}, Server: "docs", OriginalName: "lookup", State: "deferred", Delivery: "catalogue"},
		}}
	}})
	created := 0
	srv.sessionMgr = &serveSessionManager{sessions: map[string]*serveRuntime{sess.ID: rt}, factory: func(context.Context) (*serveRuntime, error) {
		created++
		return nil, errors.New("inspect must not create a runtime")
	}}
	path := "/v1/sessions/" + sess.ID + "/inspect"
	warm := decodeInspect(t, inspectRequest(srv, http.MethodGet, path))
	row := inspectDefinitionByName(t, warm.Header.Runtime.Definitions, "docs__lookup")
	if row.BlockID == "" || row.CatalogueID == "" || catalogueReads == 0 {
		t.Fatal("warm runtime did not expose both body references")
	}
	t.Run("running", func(t *testing.T) {
		rt.mu.Lock()
		defer rt.mu.Unlock()
		doc := decodeInspect(t, inspectRequest(srv, http.MethodGet, path))
		current := inspectDefinitionByName(t, doc.Header.Runtime.Definitions, row.Name)
		if current.BlockID != row.BlockID || current.CatalogueID != row.CatalogueID || current.State != "deferred" {
			t.Fatalf("definition changed during turn: %+v", current)
		}
		got := requestInspectDefinitionBodies(t, srv, path, row.BlockID, row.CatalogueID)
		if len(got.Bodies) != 2 || len(got.Missing) != 0 || len(got.Deferred) != 0 {
			t.Fatalf("bodies during turn = %+v", got)
		}
	})
	readsBeforeUnload := catalogueReads
	delete(srv.sessionMgr.sessions, sess.ID)
	doc := decodeInspect(t, inspectRequest(srv, http.MethodGet, path))
	if r := doc.Header.Runtime; r.Loaded || r.UnavailableReason != "runtime_not_loaded" || r.Definitions != nil {
		t.Fatalf("expected unloaded runtime, got %+v", r)
	}
	if len(doc.Blocks) != 1 || doc.Blocks[0].Preview != "persisted question" {
		t.Fatalf("unloaded runtime hid history: %+v", doc.Blocks)
	}
	requireMissingInspectDefinitions(t, srv, path, row.BlockID, row.CatalogueID)
	if created != 0 || len(srv.sessionMgr.sessions) != 0 || catalogueReads != readsBeforeUnload {
		t.Fatalf("inspection created %d runtimes and made %d catalogue reads after unload", created, catalogueReads-readsBeforeUnload)
	}
}
