package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/app/serve/sessionactivity"
	"github.com/term-llm/term-llm/internal/session"
)

// statusSessionIDsMax bounds an explicit `ids=` status lookup.
const statusSessionIDsMax = 100

// parseStatusSessionIDs parses `ids=a,b,c`. Nil means no explicit set was
// requested; an explicitly empty set is an error.
func parseStatusSessionIDs(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	seen := make(map[string]bool)
	ids := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		id := strings.TrimSpace(part)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("ids must list at least one session id")
	}
	if len(ids) > statusSessionIDsMax {
		return nil, fmt.Errorf("ids accepts at most %d session ids", statusSessionIDsMax)
	}
	return ids, nil
}

func (s *serveServer) handleSessionsStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeOpenAIError(w, http.StatusMethodNotAllowed, "invalid_request_error", "method not allowed")
		return
	}
	if s.store == nil {
		writeOpenAIError(w, http.StatusServiceUnavailable, "server_error", "session store not available")
		return
	}

	ctx, query := r.Context(), r.URL.Query()
	categories, err := parseSidebarSessionCategories(query.Get("categories"), false)
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}
	archived := strings.TrimSpace(query.Get("include_archived"))

	requestedIDs, err := parseStatusSessionIDs(query.Get("ids"))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	listOptions := session.ListOptions{
		// Bound the polling projection independently of the total session history.
		// The grouped sidebar pages older rows on demand; status polling is only a
		// freshness hint and must remain cheap for long-lived stores.
		Limit:            200,
		Archived:         archived == "1" || strings.EqualFold(archived, "true"),
		Categories:       categories,
		SortByActivity:   true,
		ExcludeSubagents: true,
	}
	if requestedIDs != nil {
		// Exactly the requested rows (e.g. search matches outside the recent
		// window); the caller already chose them, so no list filters apply.
		listOptions = session.ListOptions{IDs: requestedIDs, Limit: -1, Archived: true, SortByActivity: true}
	}
	sessions, err := s.store.List(ctx, listOptions)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "server_error", "failed to list sessions")
		return
	}

	// Running truth is shared with the voice session directory.
	activeIDs, durableRunning := s.runningSessionDetail(ctx)
	topLevelSessions := sessions
	if requestedIDs != nil {
		// An explicit lookup can include children, so don't treat its rows as top-level.
		topLevelSessions = nil
	}
	activity := sessionsStatusActivity{
		running: activeIDs, durableRunning: durableRunning,
		childParents: s.activeChildParents(ctx, activeIDs, topLevelSessions),
	}
	attentionStore, attentionSupported := session.AsAttentionStore(s.store)
	_, interactionProjectionSupported := session.AsResponseRunInteractionStore(s.store)
	if attentionSupported && interactionProjectionSupported {
		activity.durableInputRequired = sessionactivity.ListStatusAttention(ctx, attentionStore, session.AttentionKindInputRequired)
	}
	var compactionIDs []string
	if s.sessionMgr != nil {
		activity.runtimeInteractions = s.sessionMgr.UnresolvedInteractionSummaries()
		compactionIDs = s.sessionMgr.activeCompactionIDs()
	}
	if requestedIDs == nil {
		sessions, err = s.appendSidebarStatusSessions(ctx, sessions, activity, compactionIDs, strings.TrimSpace(query.Get("selected_session")))
		if err != nil {
			writeOpenAIError(w, http.StatusInternalServerError, "server_error", err.Error())
			return
		}
	}
	result := s.projectSessionsStatus(ctx, sessions, activity, attentionStore)

	body, _ := json.Marshal(map[string]any{"sessions": result})

	// ETag for conditional requests — avoids re-transmitting unchanged data.
	hash := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(hash[:8]) + `"`

	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if match := r.Header.Get("If-None-Match"); match == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// sessionsStatusActivity holds the activity snapshots shared by sidebar expansion
// and row projection. A live response is rechecked when each row is built.
type sessionsStatusActivity struct {
	running, childParents                map[string]bool
	durableRunning, durableInputRequired map[string]session.AttentionItem
	runtimeInteractions                  map[string]serveInteractionSummary
}

// appendSidebarStatusSessions extends the bounded sidebar window in priority
// order. Explicit ID lookups never use this expansion.
func (s *serveServer) appendSidebarStatusSessions(ctx context.Context, sessions []session.SessionSummary, activity sessionsStatusActivity, compactionIDs []string, selected string) ([]session.SessionSummary, error) {
	critical := make(map[string]bool, len(activity.running))
	maps.Copy(critical, activity.running)
	maps.Copy(critical, activity.childParents)
	for id := range activity.runtimeInteractions {
		critical[id] = true
	}
	listed := make(map[string]bool, len(sessions))
	for _, sess := range sessions {
		listed[sess.ID] = true
		delete(critical, sess.ID)
	}
	if len(critical) > 0 {
		// Ordinary active runs and interactions retain the top-level filter.
		rows, err := s.store.List(ctx, session.ListOptions{
			IDs: slices.AppendSeq(make([]string, 0, len(critical)), maps.Keys(critical)), Limit: -1, Archived: true,
			SortByActivity: true, ExcludeSubagents: true,
		})
		if err != nil {
			return nil, errors.New("failed to load active sessions")
		}
		for _, sess := range rows {
			if !critical[sess.ID] {
				continue
			}
			sessions = append(sessions, sess)
			listed[sess.ID] = true
			delete(critical, sess.ID)
		}
	}

	compactions, err := s.compactionStatusSessions(ctx, compactionIDs, listed)
	if err != nil {
		return nil, errors.New("failed to load compacting sessions")
	}
	for _, sess := range compactions {
		sessions = append(sessions, sess)
		listed[sess.ID] = true
	}
	if selected == "" || listed[selected] {
		return sessions, nil
	}
	// An explicitly opened child still needs reconciliation and response-stream
	// attachment even though it is not a sidebar/Hub row.
	rows, err := s.store.List(ctx, session.ListOptions{IDs: []string{selected}, Limit: -1, Archived: true})
	if err != nil {
		return nil, errors.New("failed to load selected session")
	}
	return append(sessions, rows...), nil
}

// statusAttention returns either batched attention or a store for per-row reads.
// A batch failure leaves attention empty; it must not fan out into extra reads.
func (s *serveServer) statusAttention(ctx context.Context, attention session.AttentionStore, sessions []session.SessionSummary) (map[string]session.AttentionState, session.AttentionStore) {
	if attention == nil {
		return nil, nil
	}
	batch, ok := session.AsAttentionBatchStore(s.store)
	if !ok {
		return nil, attention
	}
	ids := make([]string, 0, len(sessions))
	for _, sess := range sessions {
		ids = append(ids, sess.ID)
	}
	states, err := batch.GetAttentionBatch(ctx, ids)
	if err != nil {
		log.Printf("[serve] status attention projection unavailable: %v", err)
		return nil, nil
	}
	return states, nil
}

// transcript_updated_at remains for older cached clients and hub dashboards.
// Revision-aware clients use transcript_rev as the correctness signal.
type sessionsStatusEntry struct {
	Activity                 *serveSessionActivity `json:"activity"`
	ID                       string                `json:"id"`
	Number                   int64                 `json:"number,omitempty"`
	ProjectID                string                `json:"project_id,omitempty"`
	ProjectName              string                `json:"project_name,omitempty"`
	ShortTitle               string                `json:"short_title"`
	Name                     string                `json:"name,omitempty"`
	TitleGenerated           bool                  `json:"title_generated"`
	LongTitle                string                `json:"long_title"`
	Pinned                   bool                  `json:"pinned,omitempty"`
	ActiveRun                bool                  `json:"active_run,omitempty"`
	ActiveChildren           bool                  `json:"active_children,omitempty"`
	ActiveResponseID         string                `json:"active_response_id,omitempty"`
	RunEpoch                 int64                 `json:"run_epoch,omitempty"`
	StartedRev               int64                 `json:"started_rev,omitempty"`
	StartedAt                int64                 `json:"started_at,omitempty"`
	ClientMessageID          string                `json:"client_message_id,omitempty"`
	AnchorRowID              int64                 `json:"anchor_row_id,omitempty"`
	TranscriptRev            int64                 `json:"transcript_rev"`
	MsgCount                 int                   `json:"message_count"`
	LastMessageAt            int64                 `json:"last_message_at"`
	TranscriptUpdatedAt      int64                 `json:"transcript_updated_at"`
	AttentionStoreInstanceID string                `json:"attention_store_instance_id,omitempty"`
	AttentionSeq             int64                 `json:"attention_seq,omitempty"`
	AttentionResponseID      string                `json:"attention_response_id,omitempty"`
	AttentionFinalRev        int64                 `json:"attention_final_rev,omitempty"`
	SeenThroughSeq           int64                 `json:"seen_through_seq,omitempty"`
	SeenRev                  int64                 `json:"seen_rev"`
	SeenSource               string                `json:"seen_source,omitempty"`
	AttentionUnseen          bool                  `json:"attention_unseen,omitempty"`
	AttentionOutcome         string                `json:"attention_outcome,omitempty"`
	AttentionTerminalAt      int64                 `json:"attention_terminal_at,omitempty"`
	InteractionRequired      bool                  `json:"interaction_required"`
	InteractionResponseID    string                `json:"interaction_response_id,omitempty"`
	InteractionStateRev      int64                 `json:"interaction_state_rev,omitempty"`
	PendingInteractionCount  int                   `json:"pending_interaction_count,omitempty"`
	PendingInteractionKinds  []string              `json:"pending_interaction_kinds,omitempty"`
	InteractionRequiredSince int64                 `json:"interaction_required_since,omitempty"`
}

func (s *serveServer) projectSessionsStatus(ctx context.Context, sessions []session.SessionSummary, activitySources sessionsStatusActivity, attentionStore session.AttentionStore) []sessionsStatusEntry {
	attentionBySession, unbatchedAttention := s.statusAttention(ctx, attentionStore, sessions)
	result := make([]sessionsStatusEntry, 0, len(sessions))
	indexer, _ := s.transcriptIndexerForWeb()
	summaryRevisions := false
	if reporter, ok := s.store.(session.SessionSummaryTranscriptRevisionReporter); ok {
		summaryRevisions = reporter.SessionSummariesIncludeTranscriptRev()
	}
	for _, sess := range sessions {
		activity := s.sessionActivitySnapshot(sess.ID)
		transcriptRev := sess.TranscriptRev
		if indexer != nil && (!summaryRevisions || transcriptRev == 0) {
			if rev, revErr := indexer.TranscriptRev(ctx, sess.ID); revErr == nil {
				transcriptRev = rev
			}
		}
		if activity != nil {
			transcriptRev = max(transcriptRev, activity.TranscriptRev)
		}
		activeResponseID, startedRev, runEpoch, clientMessageID, anchorRowID := s.activeTranscriptRun(sess.ID)
		startedAt := int64(0)
		if run := s.responseRuns.activeRun(sess.ID); run != nil && run.created > 0 {
			startedAt = run.created * 1000
		}
		if durable, ok := activitySources.durableRunning[sess.ID]; ok && activeResponseID == "" {
			// A durable row owned by another/restarted process is authoritative for
			// the running indicator, but this process cannot serve its event stream.
			// Do not invite the browser to attach to a response ID it does not own.
			startedRev = durable.StartedRev
			startedAt = durable.StartedAt.UnixMilli()
		}
		attention := attentionBySession[sess.ID]
		if unbatchedAttention != nil {
			attention, _ = unbatchedAttention.GetAttention(ctx, sess.ID)
		}
		entry := sessionsStatusEntry{
			Activity:                 activity,
			ID:                       sess.ID,
			Number:                   sess.Number,
			ProjectID:                sess.ProjectID,
			ProjectName:              sess.ProjectName,
			ShortTitle:               sess.PreferredShortTitle(),
			Name:                     sess.Name,
			TitleGenerated:           isGeneratedTitle(sess.Name, sess.GeneratedShortTitle, sess.TitleSource),
			LongTitle:                sess.PreferredLongTitle(),
			Pinned:                   sess.Pinned,
			ActiveRun:                activitySources.running[sess.ID],
			ActiveChildren:           activitySources.childParents[sess.ID],
			ActiveResponseID:         activeResponseID,
			RunEpoch:                 runEpoch,
			StartedRev:               startedRev,
			StartedAt:                startedAt,
			ClientMessageID:          clientMessageID,
			AnchorRowID:              anchorRowID,
			TranscriptRev:            transcriptRev,
			MsgCount:                 sess.MessageCount,
			LastMessageAt:            statusMillis(sess.LastMessageAt, sess.CreatedAt),
			TranscriptUpdatedAt:      statusMillis(sess.UpdatedAt, sess.CreatedAt),
			AttentionStoreInstanceID: attention.StoreInstanceID,
			AttentionSeq:             attention.LatestAttentionSeq,
			AttentionResponseID:      attention.ResponseID,
			AttentionFinalRev:        attention.FinalRev,
			SeenThroughSeq:           attention.SeenThroughSeq,
			SeenRev:                  attention.SeenRev,
			SeenSource:               attention.SeenSource,
			AttentionUnseen:          attention.Unseen,
			AttentionOutcome:         string(attention.Outcome),
			AttentionTerminalAt:      optionalStatusMillis(attention.TerminalAt),
		}
		runtime, hasRuntime := activitySources.runtimeInteractions[sess.ID]
		// Recheck the active run after attention reads: a live run can now
		// supersede an older snapshot, including by clearing pending input.
		entry.projectInteraction(s.responseRuns.activeRun(sess.ID), runtime, hasRuntime, activitySources.durableInputRequired[sess.ID])
		result = append(result, entry)
	}
	return result
}

func (entry *sessionsStatusEntry) projectInteraction(activeRun *responseRun, runtime serveInteractionSummary, hasRuntime bool, durable session.AttentionItem) {
	var state session.ResponseRunInteractionState
	switch {
	case activeRun != nil:
		state = activeRun.interactionState()
		entry.InteractionRequired = state.Count > 0
	case hasRuntime:
		state = session.ResponseRunInteractionState{
			ResponseID: entry.ActiveResponseID, Count: runtime.Count, Kinds: runtime.Kinds, RequiredSince: runtime.RequiredSince,
		}
		// Runtime summaries without a timestamp retain the durable start time.
		if state.RequiredSince.IsZero() {
			state.RequiredSince = durable.InteractionRequiredSince
		}
		entry.InteractionRequired = state.Count > 0
	default:
		state = session.ResponseRunInteractionState{
			ResponseID: durable.ResponseID, Revision: durable.InteractionStateRev, Count: durable.PendingInteractionCount,
			Kinds: durable.PendingInteractionKinds, RequiredSince: durable.InteractionRequiredSince,
		}
		entry.InteractionRequired = durable.InteractionRequired
	}
	entry.InteractionResponseID = state.ResponseID
	entry.InteractionStateRev = state.Revision
	entry.PendingInteractionCount = state.Count
	entry.PendingInteractionKinds = slices.Clone(state.Kinds)
	entry.InteractionRequiredSince = optionalStatusMillis(state.RequiredSince)
}

func statusMillis(value, fallback time.Time) int64 {
	if value.IsZero() {
		value = fallback
	}
	return value.UnixMilli()
}

func optionalStatusMillis(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.UnixMilli()
}

// runningSessionIDs is the running-session truth shared by HTTP status polling
// and the voice session directory: in-memory active runs unioned with the
// durable AttentionKindRunning projection of another or restarted process.
func (s *serveServer) runningSessionIDs(ctx context.Context) map[string]bool {
	running, _ := s.runningSessionDetail(ctx)
	return running
}

// runningSessionDetail returns the running set plus the durable rows it was
// derived from, so a caller that also projects durable run metadata does not
// query the attention projection twice.
func (s *serveServer) runningSessionDetail(ctx context.Context) (map[string]bool, map[string]session.AttentionItem) {
	if s == nil {
		return map[string]bool{}, nil
	}
	return sessionactivity.RunningSessionDetail(ctx, s.store, s.activeSessionIDs())
}

// activeSessionIDs returns the set of session IDs that have an active run,
// either via the session manager (in-memory runtimes) or via detached
// response runs. It does NOT touch runtimes (no TTL refresh).
func (s *serveServer) activeSessionIDs() map[string]bool {
	result := make(map[string]bool)
	if s.sessionMgr != nil {
		for id, active := range s.sessionMgr.ActiveSessionIDs() {
			if active {
				result[id] = true
			}
		}
	}
	if s.responseRuns != nil {
		for id := range s.responseRuns.ActiveSessionIDs() {
			result[id] = true
		}
	}
	return result
}
