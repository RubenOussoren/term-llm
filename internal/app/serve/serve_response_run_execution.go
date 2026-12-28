package serve

import (
	"context"
	"errors"
	"log"
	"strings"

	"github.com/term-llm/term-llm/internal/app/serve/wire"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/tools"
)

func (s *serveServer) executeResponseRun(runCtx context.Context, releaseReload, closeTask, cancel func(), runTimer *responseRunTimer, mgr *responseRunManager, runtime *serveRuntime, run *responseRun, stateful, replaceHistory bool, inputMessages []core.Message, llmReq core.Request, sessionID, respID, model string, created int64, options startResponseRunOptions) {
	defer closeTask()
	defer func() { releaseReload() }()
	defer close(run.settled)
	runCtx = withNotificationWaitObserver(runCtx, run)
	if options.agentCompletion {
		runCtx = tools.ContextWithAgentRecoveryNotice(runCtx)
		defer func() {
			run.mu.Lock()
			completed := run.status == "completed" && !run.cancelRequested
			run.mu.Unlock()
			if completed {
				if err := tools.AcknowledgeAgentWake(context.Background(), session.AsAgentRunDeliveryStore(s.store), sessionID, options.agentEvents, options.agentWatches); err != nil {
					log.Printf("[agents] acknowledge wake: %v", err)
				}
				if run.agentCollectionScope != nil {
					if err := run.agentCollectionScope.Commit(context.Background(), session.AsAgentRunStore(s.store)); err != nil {
						log.Printf("[agents] commit provisional collections: %v", err)
					}
				}
			}
		}()
	} else if sessionID != "" {
		defer func() {
			run.mu.Lock()
			stopped := run.cancelRequested || run.status == "cancelled"
			run.mu.Unlock()
			if !stopped {
				s.wakeAgentParent(sessionID)
			}
		}()
	}
	defer cancel()
	if options.onDone != nil {
		defer options.onDone()
	}
	defer func() {
		mgr.clearActiveRun(sessionID, respID)
		mgr.scheduleCleanup(respID)
	}()
	if !stateful {
		defer func() {
			runtime.Close()
			s.unregisterResponseIDs(runtime)
		}()
	}
	if options.onRuntimeDone != nil {
		defer options.onRuntimeDone()
	}

	defer s.bindResponseRunCallbacks(runCtx, runtime, run, runTimer)()

	// Every execution path of this run, including a model swap, answers inline
	// client tool calls with the same runner.
	var clientToolRunner core.ClientToolRunner
	if options.clientToolRunner != nil {
		clientToolRunner = options.clientToolRunner(respID)
		if release := run.bindResponseClientToolLease(clientToolRunner); release != nil {
			defer release()
		}
		runCtx = core.ContextWithClientToolRunner(runCtx, clientToolRunner)
	}

	// Live delegates directly to a detached run, without an HTTP response request.
	if options.live != nil {
		options.runtimeSetup = linkedMCPRunGuard(options.live.linkedOwner.Principal(), runtime, options.runtimeSetup)
	}
	if options.modelSwap != nil && options.modelSwap.plan.enabled {
		s.executeResponseRunModelSwap(withServeRuntimeSetup(runtime.skillRunContext(runCtx, options), options.runtimeSetup), runtime, run, stateful, replaceHistory, inputMessages, llmReq, sessionID, respID, model, created, options)
		return
	}

	streamState := newResponseRunStreamState(model, llmReq.ReasoningEffort)
	var totalUsage core.Usage
	if saved := options.resume; saved != nil {
		streamState = saved.streamState()
		totalUsage = saved.View.Usage
	}
	var result serveRunResult
	var err error
	for {
		runtimeRunCtx := withServeRuntimeSetup(runtime.skillRunContext(runCtx, options), options.runtimeSetup)
		runtimeRunCtx = s.withLiveSettingsContext(runtimeRunCtx, options.live, sessionID)
		if clientToolRunner != nil {
			// A resume replaces runCtx, so the runner is reinstalled on it.
			runtimeRunCtx = core.ContextWithClientToolRunner(runtimeRunCtx, clientToolRunner)
		}
		result, err = runtime.RunWithEventsAndStart(runtimeRunCtx, stateful, replaceHistory, inputMessages, llmReq, func() {
			mgr.setActiveRun(sessionID, respID)
		}, func(ev core.Event) error {
			if appendErr := s.appendResponseRunEvent(runtime, run, streamState, ev); appendErr != nil {
				return appendErr
			}
			if options.onEvent != nil {
				return options.onEvent(ev)
			}
			return nil
		})
		totalUsage.Add(result.Usage)
		result.Usage = totalUsage
		var suspended *engine.SuspendedError
		if !errors.As(err, &suspended) {
			break
		}
		run.mu.Lock()
		run.usage, run.sessionUsage = result.Usage, result.SessionUsage
		run.mu.Unlock()
		runCtx, err = s.pauseResponseRun(run, runtime, streamState, suspended.Continuation, stateful, options, runCtx, &releaseReload, runTimer)
		if err != nil {
			break
		}
		llmReq = suspended.Continuation.Request
		llmReq.Resume = suspended.Continuation
		inputMessages = nil
		replaceHistory = false
	}
	runtime.endSuspension()
	if options.onResult != nil {
		options.onResult(result, err)
	}
	if err != nil {
		s.finishResponseRunError(runCtx, runtime, run, model, options.uiSession, err)
		return
	}

	if options.uiSession {
		runtime.clearLastUIRunError()
	}
	if options.resetResponseIDsOnSuccess {
		s.unregisterSessionResponseIDs(sessionID)
	}
	completedID := s.responseRunContinuationID(runCtx, runtime, sessionID, respID)
	finalModel := streamState.appliedModel(model)
	requestedEffort := strings.TrimSpace(llmReq.ReasoningEffort)
	finalEffort, finalEffortSet := streamState.appliedReasoningEffort(requestedEffort)
	if options.uiSession && (finalModel != model || finalEffort != requestedEffort || finalEffortSet != (requestedEffort != "")) {
		s.syncPersistedSessionRuntime(runCtx, sessionID, runtime, finalModel, finalEffort, "", false, "", false)
	}
	completeResponse := map[string]any{
		"id":            completedID,
		"object":        "response",
		"created":       created,
		"model":         finalModel,
		"status":        "completed",
		"usage":         usagePayload(result.Usage),
		"session_usage": usagePayload(result.SessionUsage),
		"context_usage": result.ContextUsage,
		// The client tool calls this response stopped on; authoritative even when empty.
		"pending_client_calls": wire.PendingClientCallsPayload(result.PendingClientCalls()),
	}
	if finalEffortSet {
		completeResponse["reasoning_effort"] = finalEffort
	}
	if err := run.complete(map[string]any{
		"response": completeResponse,
	}, result.Usage, result.SessionUsage); err != nil {
		log.Printf("response run %s failed to append completion event: %v", respID, err)
		return
	}
	s.scheduleAutoTitle(sessionID, runtime.providerKey)
}

func (run *responseRun) bindResponseClientToolLease(runner core.ClientToolRunner) func() {
	provider, ok := runner.(core.ClientToolLeaseProvider)
	if !ok {
		return nil
	}
	run.mu.Lock()
	run.clientToolLease = provider.ClientToolLease()
	run.mu.Unlock()
	if done, ok := runner.(interface{ ResponseClientToolsDone() }); ok {
		return done.ResponseClientToolsDone
	}
	if lease := provider.ClientToolLease(); lease != nil {
		return func() { lease.Revoke("originating response execution ended") }
	}
	return nil
}

func (s *serveServer) finishResponseRunError(ctx context.Context, runtime *serveRuntime, run *responseRun, model string, uiSession bool, err error) {
	timedOut := responseRunTimedOut(ctx)
	contextCancelled := errors.Is(err, context.Canceled) && !timedOut
	response := map[string]any{"object": "response", "created": run.created, "model": model}
	payload := map[string]any{"response": response}
	if contextCancelled {
		response["id"] = s.responseRunContinuationID(ctx, runtime, run.sessionID, run.id)
		response["status"] = "cancelled"
		if stopped, cancelErr := run.finishCancelled(payload); stopped {
			if uiSession {
				runtime.clearLastUIRunError()
			}
			if cancelErr != nil {
				log.Printf("response run %s failed to append cancellation event: %v", run.id, cancelErr)
			}
			return
		}
		// Unlike Stop, shutdown needs a visible marker after restart.
		select {
		case <-s.shutdownCh:
			err, contextCancelled = errResponseInterrupted, false
		default:
		}
	}
	errType, errMessage := responseRunErrorType(err), err.Error()
	if timedOut || errType == "timeout_error" {
		errType, errMessage = "timeout_error", responseRunDeadlineMessage(ctx, s.responseTimeout())
	}
	// A busy rejection never owned this turn's runtime. Do not persist it,
	// even when a concurrent timeout changes its client-facing error type.
	if !errors.Is(err, errServeSessionBusy) && !contextCancelled {
		s.persistResponseRunErrorEvent(ctx, runtime, run.sessionID, run.id, errType, errMessage)
	}
	response["id"] = s.responseRunContinuationID(ctx, runtime, run.sessionID, run.id)
	response["status"] = "failed"
	payload["error"] = map[string]any{"message": errMessage, "type": errType}
	hadSubscribers, failErr := run.fail(payload, errType, errMessage)
	if uiSession {
		if hadSubscribers || contextCancelled {
			runtime.clearLastUIRunError()
		} else {
			runtime.setLastUIRunError(errMessage)
		}
	}
	if failErr != nil {
		log.Printf("response run %s failed to append terminal event: %v", run.id, failErr)
	}
	if failErr != nil && uiSession && !contextCancelled {
		runtime.setLastUIRunError(errMessage)
	}
}

func (s *serveServer) bindResponseRunCallbacks(runCtx context.Context, runtime *serveRuntime, run *responseRun, runTimer *responseRunTimer) func() {
	progress := newServeSubagentProgress(realResponseRunClock{}, func(event string, data map[string]any) error {
		if s.suppressResponseRunServerToolEvent(runtime, stringValue(data["tool_name"])) {
			return nil
		}
		return run.appendEvent(event, data)
	}, runTimer.holdUntil)

	// Wire run-scoped callbacks. Each execution gets a monotonically increasing
	// owner so a delayed callback cannot target a later run that reused a call ID.
	progress.pause = runTimer.pause
	runtime.approvalMu.Lock()
	runtime.approvalEventFunc = func(event string, data map[string]any) error {
		return run.appendEvent(event, data)
	}
	runtime.approvalCtx = core.ContextWithSessionID(runCtx, run.sessionID)
	runtime.pauseResponseTimeout = runTimer.pause
	runtime.refreshResponseTimeout = runTimer.refresh
	runtime.subagentProgressOwner++
	runtime.subagentProgress = progress
	progressOwner := runtime.subagentProgressOwner
	runtime.approvalMu.Unlock()
	runtime.rebindCellApprovals(run.sessionID, func(event string, data map[string]any) error { return run.appendEvent(event, data) })
	return func() {
		runtime.approvalMu.Lock()
		if runtime.subagentProgress == progress && runtime.subagentProgressOwner == progressOwner {
			runtime.subagentProgress = nil
		}
		runtime.approvalEventFunc = nil
		runtime.approvalCtx = nil
		runtime.pauseResponseTimeout = nil
		runtime.refreshResponseTimeout = nil
		runtime.approvalMu.Unlock()
		progress.close()
	}

}

// responseRunErrorType classifies a failed response run for its client.
var errResponseInterrupted = errors.New("Server shut down before the reply finished. Check completed work before retrying.")

func responseRunErrorType(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout_error"
	case errors.Is(err, errServeSessionBusy):
		return "conflict_error"
	case errors.Is(err, errServeSessionPersistence), errors.Is(err, errResponseInterrupted):
		return "server_error"
	}
	var tooLarge *core.HistoryTooLargeError
	if errors.As(err, &tooLarge) {
		return "history_too_large"
	}
	return "invalid_request_error"
}
