package engine

import (
	"context"
	"github.com/term-llm/term-llm/internal/llm/core"
	corestream "github.com/term-llm/term-llm/internal/llm/core/stream"
	"strings"

	"github.com/term-llm/term-llm/internal/runtimeoutput"
)

type engineTurnRecovery struct {
	ctx                                        context.Context
	req                                        *core.Request
	send                                       corestream.Sender
	attempt                                    int
	settleSyncTools                            func()
	toolCalls                                  *[]core.ToolCall
	syncToolsExecuted                          *bool
	syncJournaled                              bool
	hasScriptObservation                       *bool
	nextTurn                                   *int
	recoveredToolCalls                         *map[string]core.RecoveredToolCallIdentity
	recoveredToolWork                          *bool
	recoveredAtMessageCount                    *int
	recoveryPriorErr                           *error
	syncToolCalls                              *[]core.ToolCall
	syncToolResults                            *[]core.Message
	preserveInlineToolOrder                    bool
	inlineSyncParts                            *[]core.Part
	buildOrderedInlineAssistant                func([]core.Part) core.Message
	textBuilder, reasoningBuilder              *strings.Builder
	reasoningSummaryParts                      *[]string
	reasoningItemID, reasoningEncryptedContent *string
	reasoningKind                              *core.ReasoningKind
	providerReplayParts                        *[]core.Part
	compaction                                 *runCompactionController
	turnCallback                               TurnCompletedCallback
	turnMetrics                                *core.TurnMetrics
	runID                                      string
	modelSwitchOrdinal                         *int
	responseCallback                           ResponseCompletedCallback
	finish                                     *finishStatus
	recoveryCompleted                          *bool
	sendDone                                   func() error
	stallGuard                                 *stallGuardRunState
}

// advanceCommittedTurn records the boundary before callbacks or any subsequent
// cancellation can checkpoint it. First-turn search has already been spent.
func (r *engineTurnRecovery) advanceCommittedTurn(req *core.Request) {
	*r.nextTurn = r.attempt + 1
	req.Search = false
}

func (e *Engine) recoverCommittedTurn(r *engineTurnRecovery, cause error) (bool, error) {
	if r.req.Persistent != nil || !isCommittedStreamRecoveryError(cause) {
		return false, nil
	}
	// Snapshot callback-produced sync outcomes only after settlement. Failure
	// handlers normally settle first; keeping this order makes recovery robust if
	// supervisor settlement becomes non-idempotent in the future.
	r.settleSyncTools()

	ctx, req, send, attempt := r.ctx, *r.req, r.send, r.attempt
	toolCalls, syncToolsExecuted := *r.toolCalls, *r.syncToolsExecuted
	recoveredToolCalls, recoveredToolWork := *r.recoveredToolCalls, *r.recoveredToolWork
	recoveredAtMessageCount, recoveryPriorErr := *r.recoveredAtMessageCount, *r.recoveryPriorErr
	syncToolCalls, syncToolResults := *r.syncToolCalls, *r.syncToolResults
	preserveInlineToolOrder, inlineSyncParts := r.preserveInlineToolOrder, *r.inlineSyncParts
	buildOrderedInlineAssistant := r.buildOrderedInlineAssistant
	textBuilder, reasoningBuilder := r.textBuilder, r.reasoningBuilder
	reasoningSummaryParts, reasoningItemID := *r.reasoningSummaryParts, *r.reasoningItemID
	reasoningEncryptedContent, reasoningKind := *r.reasoningEncryptedContent, *r.reasoningKind
	providerReplayParts, compaction := *r.providerReplayParts, r.compaction
	compaction.req = &req
	turnCallback, turnMetrics := r.turnCallback, *r.turnMetrics
	runID, modelSwitchOrdinal := r.runID, *r.modelSwitchOrdinal
	responseCallback, finish := r.responseCallback, *r.finish
	recoveryCompleted := *r.recoveryCompleted
	defer func() {
		*r.req = req
		*r.toolCalls = toolCalls
		*r.recoveredToolCalls = recoveredToolCalls
		*r.recoveredToolWork = recoveredToolWork
		*r.recoveredAtMessageCount = recoveredAtMessageCount
		*r.recoveryPriorErr = recoveryPriorErr
		*r.turnMetrics = turnMetrics
		*r.modelSwitchOrdinal = modelSwitchOrdinal
		*r.recoveryCompleted = recoveryCompleted
		compaction.req = r.req
	}()

	syncRecovery := len(toolCalls) == 0
	if syncRecovery && !syncToolsExecuted {
		return false, nil
	}
	// Validate the whole batch before any retry event, execution, or journal write.
	freshToolCalls, skippedRecovered, err := core.PreflightRecoveredToolCalls(toolCalls, recoveredToolCalls, req.ToolMap)
	if err != nil {
		// Do not wrap the transport cause: a conflicting batch must not retry.
		return false, err
	}
	if !syncRecovery && len(freshToolCalls) == 0 {
		return false, nil
	}

	if err := send.Send(core.Event{Type: core.EventRetry, RetryAttempt: 1, RetryMaxAttempts: 1, RetryWaitSecs: 0}); err != nil {
		return false, err
	}
	if cause != nil {
		runtimeoutput.Debug("recovering stream failure from journaled tool work", "error", cause)
	}
	recoveredToolWork = true
	recoveredAtMessageCount = len(req.Messages)
	recoveryPriorErr = cause

	callsToJournal := syncToolCalls
	var registered []core.ToolCall
	var toolResults []core.Message
	if syncRecovery {
		toolResults = syncToolResults
	} else {
		toolCalls = ensureToolCallIDs(freshToolCalls)
		if skippedRecovered {
			providerReplayParts = core.FilterSkippedFunctionCallReplayParts(providerReplayParts, recoveredToolCalls)
		}
		registered = e.locallyRecoverableCalls(toolCalls, req.ToolMap)
		callsToJournal = registered
		if len(registered) == 0 {
			callsToJournal = toolCalls
		}
	}

	var assistantMsg core.Message
	if syncRecovery && preserveInlineToolOrder && len(inlineSyncParts) > 0 {
		assistantMsg = buildOrderedInlineAssistant(inlineSyncParts)
	} else {
		assistantMsg = buildAssistantMessageWithReasoningMetadata(
			textBuilder.String(), e.withToolPreview(callsToJournal), reasoningBuilder.String(),
			reasoningSummaryParts, reasoningItemID, reasoningEncryptedContent, reasoningKind,
		)
	}
	assistantMsg = attachProviderReplayParts(assistantMsg, providerReplayParts)
	// A batch with nothing local to execute is journaled but cannot advance.
	canAdvance := syncRecovery || len(registered) > 0
	if !canAdvance && len(assistantMsg.Parts) == 0 {
		return false, cause
	}
	compaction.maybeAfterResponse(append([]core.Message{assistantMsg}, toolResults...))
	var responseHandled bool
	if len(registered) > 0 {
		responseHandled = callResponseCompletedCallback(ctx, responseCallback, attempt, assistantMsg, turnMetrics)
		var batchFinish finishStatus
		toolResults, batchFinish, err = e.executeRecoveredToolBatch(r, &req, registered, assistantMsg)
		if err != nil {
			return false, err
		}
		finish = max(finish, batchFinish)
	}

	req.Messages = append(req.Messages, assistantMsg)
	req.Messages = append(req.Messages, toolResults...)
	if len(registered) > 0 {
		recoveredToolCalls = core.RecordRecoveredToolCalls(recoveredToolCalls, toolCalls, req.ToolMap)
	}
	if canAdvance {
		r.advanceCommittedTurn(&req)
	}
	recoveredAtMessageCount = len(req.Messages)
	if turnCallback != nil {
		if canAdvance {
			turnMetrics.ToolCalls = len(callsToJournal)
		}
		messages := turnMessagesAfterResponseCallback(responseHandled, assistantMsg, toolResults)
		cbCtx, cancel := callbackContext(ctx)
		_ = turnCallback(cbCtx, attempt, messages, turnMetrics)
		cancel()
	}
	if !canAdvance {
		return false, cause
	}
	if syncRecovery {
		r.syncJournaled = true
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if done, err := finish.settleReplay(send, r.sendDone, attempt+1, getMaxTurns(req)); done {
		recoveryCompleted = err == nil
		return true, err
	}
	if err := e.applyPendingRequestModelSwitch(ctx, &req, send, runID, &modelSwitchOrdinal, attempt+1); err != nil {
		return false, err
	}
	return true, nil
}

func (e *Engine) locallyRecoverableCalls(calls []core.ToolCall, toolMap map[string]string) []core.ToolCall {
	var registered []core.ToolCall
	for _, call := range calls {
		name := call.Name
		if mapped, ok := toolMap[name]; ok {
			name = mapped
		}
		if _, ok := e.tools.Get(name); ok {
			registered = append(registered, call)
		}
	}
	return registered
}

func (e *Engine) executeRecoveredToolBatch(r *engineTurnRecovery, req *core.Request, registered []core.ToolCall, assistantMsg core.Message) ([]core.Message, finishStatus, error) {
	ctx, send := r.ctx, r.send
	var origNameByID map[string]string
	for i := range registered {
		if mapped, ok := req.ToolMap[registered[i].Name]; ok {
			if origNameByID == nil {
				origNameByID = make(map[string]string)
			}
			origNameByID[registered[i].ID] = registered[i].Name
			registered[i].Name = mapped
		}
	}

	for _, call := range registered {
		env.debugToolCall(req.Debug, call)
		info := e.getToolPreview(call)
		if err := send.Send(core.Event{Type: core.EventToolExecStart, ToolCallID: call.ID, ToolName: call.Name, ToolInfo: info, ToolArgs: call.Arguments}); err != nil {
			return nil, notFinishing, err
		}
	}

	transcriptForApproval := buildApprovalTranscript(req.ApprovalTranscriptPrefix, req.Messages, assistantMsg)
	toolResults, batchFinish, err := e.executeToolCalls(ctx, registered, req.ParallelToolCalls, send, req.Debug, req.DebugRaw, transcriptForApproval)
	if err != nil {
		return nil, notFinishing, err
	}
	r.stallGuard.observeToolResults(toolResults...)

	// The execution slice is disposable; only result names enter the transcript.
	if origNameByID != nil {
		for _, message := range toolResults {
			for _, part := range message.Parts {
				if result := part.ToolResult; result != nil {
					if original, ok := origNameByID[result.ID]; ok {
						result.Name = original
					}
				}
			}
		}
	}
	return toolResults, batchFinish, nil
}
