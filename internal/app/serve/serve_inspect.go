package serve

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/app/serve/sessionactivity"
	"github.com/term-llm/term-llm/internal/inspect"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/tools"
)

const (
	inspectBodiesMaxIDs        = 64
	inspectBodiesMaxQueryBytes = 8 * 1024
)

var inspectBlockIDPattern = regexp.MustCompile(`^(?:(?:m\d+|i\d+)(?:\.p\d+)?\.[a-z_]+|runtime\.(?:system_prompt|tool\.\d+|definition\.[0-9a-f]{64}))$`)

func parseInspectBodyIDs(raw string) ([]string, error) {
	if len(raw) > inspectBodiesMaxQueryBytes {
		return nil, fmt.Errorf("inspect bodies query is too long")
	}
	if raw == "" {
		return []string{}, nil
	}
	ids := strings.Split(raw, ",")
	if len(ids) > inspectBodiesMaxIDs {
		return nil, fmt.Errorf("too many inspect body IDs (maximum %d)", inspectBodiesMaxIDs)
	}
	for _, id := range ids {
		if !inspectBlockIDPattern.MatchString(id) {
			return nil, fmt.Errorf("invalid inspect body ID %q", id)
		}
	}
	return ids, nil
}

func (s *serveServer) handleSessionInspect(w http.ResponseWriter, r *http.Request, sessionID string) {
	document, ok := s.loadInspectDocument(w, r, sessionID)
	if !ok {
		return
	}
	writeTranscriptJSON(w, r, document.TranscriptRev, document)
}

func (s *serveServer) handleSessionInspectBodies(w http.ResponseWriter, r *http.Request, sessionID string) {
	if len(r.URL.RawQuery) > inspectBodiesMaxQueryBytes {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "inspect bodies query is too long")
		return
	}
	ids, err := parseInspectBodyIDs(r.URL.Query().Get("ids"))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	document, ok := s.loadInspectDocument(w, r, sessionID)
	if !ok {
		return
	}
	writeTranscriptJSON(w, r, document.TranscriptRev, document.ResolveBodies(ids))
}

func (s *serveServer) loadInspectDocument(w http.ResponseWriter, r *http.Request, sessionID string) (*inspect.Document, bool) {
	// This loader reads the store first and only peeks at an existing runtime. It
	// neither creates one nor renews its idle TTL, and TryLocks runtime history.
	meta, messages, rt, ok := s.loadStatsInputs(w, r, sessionID)
	if !ok {
		return nil, false
	}
	rev := int64(-1)
	if reader, ok := s.store.(interface {
		TranscriptRev(context.Context, string) (int64, error)
	}); ok {
		var err error
		rev, err = reader.TranscriptRev(r.Context(), sessionID)
		if err != nil {
			writeOpenAIError(w, 500, "server_error", "failed to get inspect revision")
			return nil, false
		}
	}
	scope := "persisted_history"
	if s.store == nil {
		scope = "runtime_history"
		// NewMessage supplies wall-clock timestamps to the fallback loader, but
		// these are not historical timestamps. Omit them so an unchanged runtime
		// snapshot has a stable ETag; part-level timestamps remain available.
		for i := range messages {
			messages[i].CreatedAt = time.Time{}
		}
	}
	opts := inspect.Options{SessionID: sessionID, TranscriptRev: rev, Scope: scope, Session: meta, Runtime: inspectRuntimeSnapshot(rt, sessionID)}
	var engine *engine.Engine
	if rt != nil {
		engine = rt.engine
	}
	opts.CacheKeepalive = inspect.CacheKeepalive(s.store, engine, sessionID)
	opts.ChildSessionIDs = func(name, content string) []string {
		if name == tools.SpawnAgentToolName {
			if id := s.validatedSpawnChildID(sessionID, inspect.ExtractSessionIDFromSpawnAgentResult(content)); id != "" {
				return []string{id}
			}
			return nil
		}
		ids, _ := sessionactivity.ResultTargets(name, content, func(id string) string { return s.validatedSpawnChildID(sessionID, id) })
		return ids
	}
	return inspect.Project(messages, opts), true
}

func inspectRuntimeSnapshot(rt *serveRuntime, sessionID string) inspect.RuntimeOptions {
	if rt == nil {
		return inspect.RuntimeOptions{UnavailableReason: "runtime_not_loaded"}
	}
	// A turn holds mu while streaming. Only the mutable prompt needs it;
	// the registry, approval mode and discovery planner synchronize their reads.
	out := inspect.RuntimeOptions{Loaded: true}
	if rt.mu.TryLock() {
		out.SystemPrompt = rt.systemPrompt
		rt.mu.Unlock()
	} else if rt.engine == nil {
		out.UnavailableReason = "runtime_busy"
	}
	engine := rt.engine
	if engine == nil {
		return out
	}
	var approval *tools.ApprovalManager
	if rt.toolMgr != nil {
		approval = rt.toolMgr.ApprovalMgr
	}
	local := tools.FilterToolSpecsForApprovalMode(engine.FilterAllowedToolSpecs(engine.Tools().AllSpecs()), approval)
	catalogue := engine.InspectCatalogue(sessionID)
	legacy := local
	if catalogue != nil {
		// Keep the legacy list active-only, using the same authorized snapshot.
		// The catalogue carries sanitized diagnostics rather than raw reasons.
		out.ToolDiscovery = catalogue.Diagnostics
		for _, entry := range catalogue.Entries {
			if entry.State == "pinned" || entry.State == "active" {
				legacy = append(legacy, entry.Spec)
			}
		}
	} else {
		legacy = append(legacy, engine.FilterAllowedToolSpecs(engine.ToolDiscoveryActiveSpecs(sessionID))...)
		if diagnostics, ok := engine.ToolDiscoveryDiagnostics(sessionID); ok {
			out.ToolDiscovery = &diagnostics
		}
	}
	out.Tools = inspectRuntimeTools(legacy, approval)
	if catalogue == nil {
		local = out.Tools // Preserve legacy active definitions without guessing state.
	}
	out.Definitions = inspect.BuildDefinitions(sessionID, local, catalogue)
	return out
}

func inspectRuntimeTools(specs []core.ToolSpec, approval *tools.ApprovalManager) []core.ToolSpec {
	specs = tools.FilterToolSpecsForApprovalMode(specs, approval)
	byName := make(map[string]core.ToolSpec, len(specs))
	for _, spec := range specs {
		byName[spec.Name] = spec
	}
	specs = make([]core.ToolSpec, 0, len(byName))
	for _, spec := range byName {
		specs = append(specs, spec)
	}
	slices.SortFunc(specs, func(a, b core.ToolSpec) int { return strings.Compare(a.Name, b.Name) })
	return specs
}
