package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/term-llm/term-llm/internal/llm/core"
	corestream "github.com/term-llm/term-llm/internal/llm/core/stream"
	"github.com/term-llm/term-llm/internal/llm/engine/swarmcommand"
	"github.com/term-llm/term-llm/internal/restart"
	"github.com/term-llm/term-llm/internal/runtimeoutput"
)

func observeMainModelSelection(ctx context.Context, req *core.Request, stream core.Stream, compaction *runCompactionController) {
	if !compaction.softActive && !req.Ephemeral {
		core.ObserveStreamModelSelection(ctx, req.SessionID, stream)
	}
}

func (e *Engine) requestNativeToolFallback(req *core.Request, planner core.ToolSurfacePlanner, runID string, cause error, committed bool) (bool, string) {
	if req.Persistent != nil || req.NativeToolDiscovery == nil || cause == nil || errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) || IsContextOverflowError(cause) {
		return false, ""
	}
	nativePlanner, ok := planner.(core.NativeToolDiscoveryPlanner)
	if !ok {
		return false, ""
	}
	fallback, reason := nativePlanner.FallbackNativeToolDiscovery(runID, cause, committed)
	if fallback {
		resetProviderConversation(e.provider)
		runtimeoutput.Warn("native tool discovery fell back to portable", "reason", reason, "session_id", req.SessionID)
	}
	return fallback, reason
}

func (e *Engine) openProviderTurnStream(ctx context.Context, req *core.Request, send corestream.Sender, task *restart.Task, checkpointErr error, baseMessageCount, maxTurns int, planner core.ToolSurfacePlanner, runID string, modelSwitchOrdinal *int, originalToolChoice core.ToolChoice, forcedChoice *forcedChoiceState, originalTools *[]core.ToolSpec, compaction *runCompactionController, requestNativeFallback func(error, bool) (bool, string), attempt int, providerInFlight *bool, swarm *swarmcommand.Turn) (core.Stream, error) {
	if task.Pending() && checkpointErr == nil {
		return nil, e.suspend(ctx, *req, attempt, nil, false, baseMessageCount)
	}
	// The final provider turn has no later agentic boundary. Reject arrivals
	// throughout that stream instead of accepting steering it cannot consume.
	e.beginSteeringRun(attempt < maxTurns-1)
	// A model-activated skill can tighten the filter between turns. Remove
	// now-disallowed ordinary definitions before the planner adds its narrowly
	// owned control surface for this exact run.
	req.Tools = e.FilterAllowedToolSpecs(req.Tools)
	// Choose this follow-up turn's tool_choice before the planner prepares it:
	// the planner validates forced tool_search against its discovery cutoff, so it
	// must not see a force that a previous turn already satisfied. The final turn
	// is handled below (LastTurnToolChoice); an active soft compaction owns it.
	if attempt > 0 && attempt != maxTurns-1 && !compaction.softActive {
		if *forcedChoice == forcedChoiceRetryNext {
			// The previous turn ignored a forced tool_choice; retry it forced.
			// The state is spent when this turn completes, so an uncommitted
			// retry of the same turn stays forced.
			req.ToolChoice = originalToolChoice
		} else {
			// Ensure we are in Auto mode for follow-up turns in the loop
			req.ToolChoice = core.ToolChoice{Mode: core.ToolChoiceAuto}
		}
	}
	if err := e.prepareTurnToolSurface(ctx, req, planner, runID, attempt, maxTurns, originalTools); err != nil {
		return nil, err
	}
	if err := e.prepareSwarmAndCompactTurn(ctx, req, compaction, swarm); err != nil {
		return nil, err
	}
	if err := e.warnNearTurnContextLimit(req, send, compaction, attempt); err != nil {
		return nil, err
	}
	// Prepare the final turn (follow-up turns were prepared before the planner).
	if attempt == maxTurns-1 && attempt > 0 && !compaction.softActive {
		if core.MessageText(req.Messages[len(req.Messages)-1]) != stopSearchToolHint { // unless it's retried
			req.Messages = append(req.Messages, core.RequestOnlyText(core.RoleDeveloper, stopSearchToolHint))
		}
		if req.LastTurnToolChoice != nil {
			req.ToolChoice = *req.LastTurnToolChoice
		}
	}

	if err := compaction.emitResumePhase(); err != nil {
		return nil, err
	}

	if err := e.applyPendingRequestModelSwitch(ctx, req, send, runID, modelSwitchOrdinal, attempt); err != nil {
		return nil, err
	}

	e.applyPendingServiceTier(req)
	providerReq := e.prepareRunProviderRequest(ctx, *req, compaction.recall, compaction.softActive)
	if err := swarm.Project(&providerReq); err != nil {
		return nil, err
	}
	e.addSwarmHint(ctx, &providerReq)
	providerReq.ProviderConversation.CanCondense = compaction.canCondense()

	// Log per-turn request state
	// For attempt 0: captures state after applyExternalSearch modifications
	// For attempt > 0: captures tool results appended in previous turn
	if e.debugLogger != nil {
		e.debugLogger.LogTurnRequest(attempt, e.provider.Name(), providerReq.Model, providerReq)
	}

	if req.DebugRaw {
		env.debugRawRequest(req.DebugRaw, e.provider.Name(), e.provider.Credential(), providerReq, fmt.Sprintf("Request (turn %d)", attempt))
	}

	e.ClearInlineFlush()
	if task.Pending() && checkpointErr == nil {
		return nil, e.suspend(ctx, *req, attempt, nil, false, baseMessageCount)
	}
	if err := e.awaitSteeringDispatch(ctx); err != nil {
		return nil, err
	}
	*providerInFlight = true
	providerCtx := ctx
	if compaction.softActive && compaction.recall != nil {
		compaction.recall.offered.Store(0)
		providerCtx = withoutRecallAdmission(ctx)
	}
	stream, err := e.provider.Stream(providerCtx, providerReq)
	if err != nil {
		return nil, e.handleProviderOpenFailure(send, compaction, *originalTools, originalToolChoice, requestNativeFallback, err)
	}

	swarm.Report(send)
	e.rememberTurnRequest(providerReq)
	return stream, nil
}

func (e *Engine) prepareTurnToolSurface(ctx context.Context, req *core.Request, planner core.ToolSurfacePlanner, runID string, attempt, maxTurns int, originalTools *[]core.ToolSpec) error {
	if planner != nil {
		resetReason, err := planner.PrepareTurn(ctx, e.provider, req, runID, attempt, maxTurns)
		if err != nil {
			return fmt.Errorf("prepare tool discovery turn: %w", err)
		}
		if resetReason != "" {
			resetProviderConversation(e.provider)
			runtimeoutput.Debug("reset provider conversation for tool-surface change", "reason", resetReason, "session_id", req.SessionID, "turn", attempt)
		}
	}
	clearEmptyToolChoice(req)

	// Inject any tool specs registered mid-loop (e.g. via skill activation).
	pending := e.drainPendingToolSpecs(runID)
	if len(pending) == 0 {
		return nil
	}
	for _, spec := range e.FilterAllowedToolSpecs(pending) {
		if canAppendPendingTool(req.Tools, spec.Name) {
			req.Tools = append(req.Tools, spec)
		}
		if canAppendPendingTool(*originalTools, spec.Name) {
			*originalTools = append(*originalTools, spec)
		}
	}
	return nil
}

// Without automatic compaction, warn when a follow-up turn nears the limit.
func (e *Engine) warnNearTurnContextLimit(req *core.Request, send corestream.Sender, compaction *runCompactionController, attempt int) error {
	if compaction.config != nil || compaction.inputLimit <= 0 || e.contextNoticeEmitted.Load() || attempt <= 0 {
		return nil
	}
	threshold := int(float64(compaction.inputLimit) * DefaultThresholdRatio)
	est := e.estimatedTokens(req.Messages)
	if est < threshold {
		return nil
	}
	e.contextNoticeEmitted.Store(true)
	pct := int(100 * float64(est) / float64(compaction.inputLimit))
	return send.Send(core.Event{Type: core.EventPhase, Text: fmt.Sprintf(core.WarningPhasePrefix+"context is %d%% full. Add auto_compact: true to your config to enable automatic compaction.", pct)})
}

func (e *Engine) handleProviderOpenFailure(send corestream.Sender, compaction *runCompactionController, originalTools []core.ToolSpec, originalToolChoice core.ToolChoice, requestNativeFallback func(error, bool) (bool, string), err error) error {
	// Try compacting and retrying a context overflow once.
	if compaction.config != nil && IsContextOverflowError(err) && !compaction.reactiveDone {
		retry, reactErr := compaction.compactReactiveOverflow(originalTools, originalToolChoice)
		if reactErr != nil {
			return reactErr
		}
		if retry {
			return errEngineTurnRetry
		}
	}
	if compaction.softActive {
		compaction.restoreSoftFailure(originalTools, originalToolChoice, err)
	}
	if compaction.config == nil && compaction.inputLimit > 0 && !e.contextNoticeEmitted.Load() && IsContextOverflowError(err) {
		e.contextNoticeEmitted.Store(true)
		if err := send.Send(core.Event{Type: core.EventPhase, Text: core.WarningPhasePrefix + "context overflow. Add auto_compact: true to your config to enable automatic compaction."}); err != nil {
			return err
		}
	}
	if fallback, reason := requestNativeFallback(err, false); fallback {
		if sendErr := send.Send(core.Event{Type: core.EventPhase, Text: core.WarningPhasePrefix + reason}); sendErr != nil {
			return sendErr
		}
		return errEngineTurnRetry
	}
	return err
}
