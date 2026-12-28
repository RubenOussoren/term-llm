package serve

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	appruntime "github.com/term-llm/term-llm/internal/app/runtime"
	"github.com/term-llm/term-llm/internal/session"
)

// Reuse the prepared runtime, or keep an already-active runtime on its last
// selection until ordinary run admission handles the follow-up. Neither path
// publishes a new selection. Fresh-history replacement always requires idle.
func (s *serveServer) runtimeServingSelection(request serveRuntimeRequest, ticket *SessionInputTicket, durableProvider string) *serveRuntime {
	if request.fresh {
		return nil
	}
	selected := request.Inputs
	activeOnly := selected == nil
	activeRun := false
	if activeOnly {
		if selected = ticket.Previous(); selected == nil {
			return nil
		}
		activeRun = s.ensureResponseRuns().activeRunID(request.SessionID) != ""
	}
	m := s.sessionMgr
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.creating[request.SessionID] != nil {
		return nil
	}
	if _, reserved := m.reserved.Load(request.SessionID); reserved {
		return nil
	}
	current := m.sessions[request.SessionID]
	if !ticket.Current() || !runtimeKeepsSessionIdentity(current, durableProvider) {
		return nil
	}
	if !runtimeHasSelectedInputs(current, selected) || (activeOnly && !activeRun && !current.hasActiveActivity()) {
		return nil
	}
	current.Touch()
	return current
}

// prepareUIRuntime is an owning-surface operation, never a hydration hook.
// Election/waiting precedes operation ownership. The old idle runtime remains
// installed until tools, persistence, and history are ready to publish together.
func (s *serveServer) prepareUIRuntime(ctx context.Context, request serveRuntimeRequest, binding serveWorkspaceBinding) (*serveRuntime, error) {
	if !request.RefreshInputs || request.SessionID == "" {
		return nil, fmt.Errorf("session input preparation requires a durable UI conversation")
	}
	refresher, ok := session.AsSessionInputRefresher(s.store)
	if !ok {
		return nil, fmt.Errorf("session store does not support input refresh")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request.RuntimeDir = binding.RuntimeDir
	request.Agent = s.requestedRuntimeAgent(ctx, request.SessionID, request.Agent)
	inputBinding := InputBinding(request.Agent, request.RuntimeDir)
	var ticket *SessionInputTicket
	var err error
	if request.fresh {
		ticket, err = ProcessSessionInputs().AcquireFresh(ctx, s.store, request.SessionID, inputBinding)
	} else {
		ticket, err = ProcessSessionInputs().Acquire(ctx, s.store, request.SessionID, inputBinding)
	}
	if err != nil {
		return nil, err
	}
	defer ticket.Fail()
	request.Inputs = ticket.Selected()
	agentEdited := ticket.AgentEdited()
	// Reuse is judged against the session's durable provider, never the
	// requested one: a mid-conversation model swap deliberately asks for a
	// different provider and owns the transition itself, while a runtime that
	// disagrees with the durable session is the poisoned one that must go.
	durableProvider, durableModel := s.persistedRuntimeIdentity(ctx, request.SessionID)
	// A ready selection is not an idle-only operation. Follow-ups and side
	// activity must reach their normal admission paths without preparing again.
	// Later execution still verifies runtime identity under the admission pin.
	if current := s.runtimeServingSelection(request, ticket, durableProvider); current != nil {
		return current, nil
	}
	old, release, err := s.sessionMgr.lockIdleMetadataMutation(request.SessionID)
	if err != nil {
		// A response can take ownership between the first check and idle lock.
		if current := s.runtimeServingSelection(request, ticket, durableProvider); current != nil {
			return current, nil
		}
		return nil, err
	}
	defer release()
	if !ticket.Current() {
		return nil, errServeSessionBusy
	}
	if old != nil && request.Inputs != nil && old.inputs.Load() == request.Inputs && runtimeKeepsSessionIdentity(old, durableProvider) {
		old.Touch()
		return old, nil
	}
	if s.ensureResponseRuns().activeRunID(request.SessionID) != "" {
		return nil, errServeSessionBusy
	}
	// Reserve capacity before constructing or committing. All installers account
	// for this slot, so a disconnect after commit cannot make publication lose it.
	m := s.sessionMgr
	if old == nil {
		m.mu.Lock()
		evicted, err := m.makeRoomForNewSessionLocked()
		if err == nil {
			m.preparationSlots++
		}
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		defer func() { m.mu.Lock(); m.preparationSlots--; m.mu.Unlock() }()
		defer m.retireRuntime(evicted)
	}
	if err := s.resolveUIRuntimeRebuild(ctx, &request, old, durableProvider, durableModel, agentEdited); err != nil {
		return nil, err
	}
	return s.replaceUIRuntimeUnderPin(ctx, m, request, binding, inputBinding, ticket, refresher, old, release, agentEdited)
}

func (s *serveServer) resolveUIRuntimeRebuild(ctx context.Context, request *serveRuntimeRequest, old *serveRuntime, durableProvider, durableModel string, agentEdited bool) error {
	if old == nil || request.fresh {
		// Fresh replacements still surface lookup errors but don't inherit the
		// persisted identity (or any in-memory settings).
		persisted, err := s.store.Get(ctx, request.SessionID)
		if err != nil || persisted == nil || request.fresh {
			return err
		}
		request.Provider = appruntime.ResolveSessionProviderKey(s.cfgRef, persisted)
		request.Model = persisted.Model
		return nil
	}

	if strings.TrimSpace(request.Provider) == "" || !runtimeKeepsSessionIdentity(old, durableProvider) {
		// Reuse the durable identity read during admission. The installed
		// runtime might have been warmed on the wrong (default) provider.
		request.Provider, request.Model = runtimeProviderKey(old), old.defaultModel
		if durableProvider != "" {
			request.Provider, request.Model = durableProvider, durableModel
		}
	}
	if old.settings != nil && !agentEdited {
		prior := *old.settings
		prior.Search, prior.MCP, prior.MaxTurns = old.search, old.mcpSetting, old.maxTurns
		request.settings = &prior
		request.agentSkills = &old.agentSkills
	}
	mode := old.requestedApprovalMode()
	request.approvalMode = &mode
	return nil
}

// replaceUIRuntimeUnderPin owns the candidate until publication. On failure it
// can leave the old runtime installed only if its durable inputs survived.
func (s *serveServer) replaceUIRuntimeUnderPin(
	ctx context.Context, m *serveSessionManager, request serveRuntimeRequest,
	binding serveWorkspaceBinding, inputBinding SessionInputBinding,
	ticket *SessionInputTicket, refresher session.SessionInputRefresher,
	old *serveRuntime, release func(), agentEdited bool,
) (*serveRuntime, error) {
	createReq, err := s.withDurablePromptForRequest(ctx, request, inputBinding, ticket.Owner())
	if err != nil {
		return nil, err
	}
	candidate, err := s.createRequestRuntime(ctx, createReq)
	if err != nil {
		return nil, err
	}
	if candidate.store == nil {
		candidate.store = s.store
	}
	published, committed := false, false
	defer func() {
		if published {
			return
		}
		candidate.Close()
		if !committed || old == nil {
			return
		}
		old.retiredInputs.Store(true)
		m.mu.Lock()
		if m.sessions[request.SessionID] == old {
			delete(m.sessions, request.SessionID)
		}
		m.mu.Unlock()
		release()
		m.retireRuntime(old)
	}()

	// A fresh replacement retires the same old runtime but must not inherit
	// its in-memory policies, executable registry, or context estimates.
	prior := old
	if request.fresh {
		prior = nil
	}
	if err := s.configureUIRuntimeCandidate(ctx, request, binding, candidate, prior, agentEdited); err != nil {
		return nil, err
	}
	pair := SessionInputSelection{BasePrompt: candidate.systemPrompt, Prompt: candidate.systemPrompt, Tools: candidate.toolsSetting, PromptFrozen: true}
	candidate.promptFrozen = true
	owner := ticket.Owner()
	if owner {
		result, err := refreshPreparedSessionInputs(ctx, refresher, request.SessionID, inputBinding, request.fresh, &pair, candidate, agentEdited)
		if err != nil {
			return nil, err
		}
		committed = result.Changed() || agentEdited
		if committed {
			ticket.MarkCommitted()
		}
	}
	if owner && !committed && prior != nil && prior.store != nil && prior.systemPrompt == pair.Prompt && EqualSessionTools(prior.toolsSetting, pair.Tools) {
		selection := ticket.Finish(pair)
		if selection == nil {
			return nil, errServeSessionBusy
		}
		prior.promptBinding = inputBinding
		prior.applyFrozenPrompt(pair.Prompt)
		prior.toolsSetting = pair.Tools
		if prior.sessionMeta != nil {
			prior.sessionMeta.Tools = pair.Tools
		}
		prior.inputs.Store(selection)
		// The existing executable registry and prompt already match. Keep
		// its live provider continuation and context-estimate baseline.
		return prior, nil
	}

	// After commit complete publication even if the requester disconnected. No
	// continuation import or model execution occurs during this preparation.
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer finishCancel()
	if err := m.publishUIRuntimeCandidate(finishCtx, request, ticket, pair, candidate, old, prior); err != nil {
		return nil, err
	}
	published = true
	release()
	if old != nil {
		m.retireRuntime(old)
	}
	return candidate, nil
}

func (s *serveServer) configureUIRuntimeCandidate(ctx context.Context, request serveRuntimeRequest, binding serveWorkspaceBinding, candidate, prior *serveRuntime, agentEdited bool) error {
	if prior != nil {
		if !agentEdited {
			candidate.search = prior.search
			candidate.maxTurns = prior.maxTurns
			candidate.forceExternalSearch = prior.forceExternalSearch
		}
		candidate.autoCompact = prior.autoCompact
		candidate.approvalDefault = prior.approvalDefault
	}
	if err := s.ensurePersistedSessionForProjectBinding(ctx, request.SessionID, candidate, request.Model); err != nil {
		return err
	}
	if err := s.bindResolvedWorkspace(ctx, request.SessionID, candidate, binding); err != nil {
		return err
	}
	if err := s.ensureRuntimeBaseDirForSession(ctx, request.SessionID, candidate); err != nil {
		return err
	}
	return s.ensureRuntimeMCPForSession(ctx, request.SessionID, candidate)
}

func (m *serveSessionManager) publishUIRuntimeCandidate(ctx context.Context, request serveRuntimeRequest, ticket *SessionInputTicket, pair SessionInputSelection, candidate, old, prior *serveRuntime) error {
	candidate.toolsSetting = pair.Tools
	if candidate.sessionMeta != nil {
		candidate.sessionMeta.Tools = pair.Tools
	}
	if !candidate.ensurePersistedSession(ctx, request.SessionID, nil) {
		return errServeSessionPersistence
	}
	applyPersistedContextEstimate(candidate.engine, candidate.sessionMeta)
	if prior != nil && prior.engine != nil {
		total, count := prior.engine.ContextEstimateBaseline()
		if total > 0 {
			candidate.engine.SetContextEstimateBaseline(total, count)
		}
	}
	candidate.configureSideQuestionContext()

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errServeSessionManagerClosed
	}
	if ticket.Owner() {
		candidate.inputs.Store(ticket.Finish(pair))
	} else if ticket.Current() {
		candidate.inputs.Store(request.Inputs)
	}
	if candidate.inputs.Load() == nil {
		return errServeSessionBusy
	}
	candidate.Touch()
	m.sessions[request.SessionID] = candidate
	if old != nil {
		old.retiredInputs.Store(true)
	}
	return nil
}

func (s *serveServer) withDurablePromptForRequest(ctx context.Context, request serveRuntimeRequest, binding SessionInputBinding, owner bool) (serveRuntimeRequest, error) {
	if !owner || request.fresh || request.Inputs != nil {
		return request, nil
	}
	pinned, ok, err := ResolveOrSeedDurablePrompt(ctx, s.store, request.SessionID, binding)
	if err != nil || !ok {
		return request, err
	}
	request.Inputs = &SessionInputSelection{BasePrompt: pinned, Prompt: pinned, PromptFrozen: true}
	return request, nil
}

func refreshPreparedSessionInputs(ctx context.Context, refresher session.SessionInputRefresher, id string, binding SessionInputBinding, forcePrompt bool, pair *SessionInputSelection, candidate *serveRuntime, agentEdited bool) (session.SessionInputRefreshResult, error) {
	refreshCtx := session.WithPromptWindowRefreshCommit(ctx, session.NormalizePromptWindowBinding(binding.Agent, binding.Dir), forcePrompt)
	var result session.SessionInputRefreshResult
	var err error
	if agentEdited {
		result, err = refresher.RefreshSessionInputs(refreshCtx, id, pair.Prompt, pair.Tools, EqualSessionTools, session.ResetSessionInputProviderState)
	} else {
		result, err = refresher.RefreshSessionInputs(refreshCtx, id, pair.Prompt, pair.Tools, EqualSessionTools)
	}
	if err != nil {
		return result, err
	}
	if result.Prompt != pair.Prompt {
		pair.BasePrompt, pair.Prompt = result.Prompt, result.Prompt
		candidate.applyFrozenPrompt(result.Prompt)
	}
	pair.Tools = result.Tools
	return result, nil
}

// admitSynchronousActivity transfers a short identity/installation pin to an
// activity lease before releasing the operation lock. Metadata writes remain
// available while lifecycle operations still see the runtime as busy, even
// before provider execution or between fallback/goal turns. A model swap also
// leases its retained source so rollback cannot expose a false idle window.
func (m *serveSessionManager) admitSynchronousActivity(id string, rt *serveRuntime, retained ...*serveRuntime) (func(), error) {
	releasePin, err := m.pinCurrentRuntime(id, rt)
	if err != nil {
		return nil, err
	}
	if rt.compacting.Load() {
		releasePin()
		return nil, errServeSessionBusy
	}
	owners := []*serveRuntime{rt}
	for _, candidate := range retained {
		if candidate == nil {
			continue
		}
		duplicate := false
		for _, owner := range owners {
			duplicate = duplicate || candidate == owner
		}
		if !duplicate {
			owners = append(owners, candidate)
		}
	}
	for _, owner := range owners {
		owner.admittedActivity.Add(1)
	}
	releasePin()
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, owner := range owners {
				owner.admittedActivity.Add(-1)
			}
		})
	}, nil
}

// pinCurrentRuntime orders admission with replacement. Callers must release
// after publishing activity ownership, never hold it across a model call.
func (m *serveSessionManager) pinCurrentRuntime(id string, rt *serveRuntime) (func(), error) {
	operation := m.sessionOperation(id)
	if !operation.TryLock() {
		return nil, errServeSessionBusy
	}
	m.mu.Lock()
	current := m.sessions[id]
	_, reserved := m.reserved.Load(id)
	if m.closed || reserved || current != rt || m.creating[id] != nil {
		m.mu.Unlock()
		operation.Unlock()
		return nil, errServeSessionBusy
	}
	m.reserved.Store(id, struct{}{})
	m.mu.Unlock()
	return func() { m.reserved.Delete(id); operation.Unlock() }, nil
}

// Metadata writers need not wait for an active streaming runtime mutex, but
// their read/update pair must not straddle a committed input replacement.
func (s *serveServer) lockSessionInputMetadata(id string) (func(), error) {
	if s.sessionMgr == nil {
		return func() {}, nil
	}
	operation := s.sessionMgr.sessionOperation(id)
	if !operation.TryLock() {
		return nil, errServeSessionBusy
	}
	return operation.Unlock, nil
}

// applyRequestRuntimeState installs the request's prepared inputs on a freshly
// created runtime and carries its swap candidacy across. A candidate runs ahead
// of its durable row, so carry the flag to prevent premature retirement.
func applyRequestRuntimeState(rt *serveRuntime, request serveRuntimeRequest) {
	if rt == nil {
		return
	}
	rt.promptBinding = InputBinding(request.Agent, request.RuntimeDir)
	rt.inputs.Store(request.Inputs)
	if request.swapCandidate {
		rt.swapCandidate.Store(true)
	}
}
