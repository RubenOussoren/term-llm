package serve

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
)

func (rt *serveRuntime) InterruptMessage(ctx context.Context, msg core.Message, displayText string, steeringID string, fastProvider core.Provider, delivery interruptDelivery, origins ...engine.SteeringOrigin) (engine.InterruptAction, bool, error) {
	steeringID = strings.TrimSpace(steeringID)
	if delivery == "" {
		delivery = interruptDeliveryAuto
	} else if delivery != interruptDeliveryAuto && delivery != interruptDeliverySteer {
		return engine.InterruptSteer, false, fmt.Errorf("unsupported interrupt delivery %q", delivery)
	}
	if steeringID != "" && msg.Role == core.RoleUser {
		msg.ClientMessageID = steeringID
	}
	durableMsg := core.StripEphemeralParts(msg)
	fingerprint := ""
	if steeringID != "" {
		var err error
		fingerprint, err = steeringFingerprint(durableMsg, displayText, delivery)
		if err != nil {
			return engine.InterruptSteer, false, err
		}
	}

	classifyText := strings.TrimSpace(displayText)
	if classifyText == "" {
		classifyText = strings.TrimSpace(core.MessageText(durableMsg))
	}
	attachmentSummary := core.MessageAttachmentSummary(durableMsg)
	if classifyText == "" {
		classifyText = attachmentSummary
	} else if attachmentSummary != "" {
		classifyText += " " + attachmentSummary
	}

	rt.interruptMu.Lock()
	// Cancellation remains a shared control; guidance uses the turn's immutable
	// selection, never mutable runtime fields protected by the long-held run lock.
	cancelOnly := false
	if delivery == interruptDeliveryAuto && attachmentSummary == "" {
		action, immediate := engine.ClassifyInterruptImmediate(classifyText)
		cancelOnly = immediate && action == engine.InterruptCancel
	}
	state, call, activity, err := rt.beginInterrupt(ctx, steeringID, fingerprint, cancelOnly)
	rt.interruptMu.Unlock()
	if err != nil {
		return engine.InterruptSteer, false, err
	}
	if state == nil {
		select {
		case <-call.done:
			return call.action, true, call.err
		case <-ctx.Done():
			return engine.InterruptSteer, true, ctx.Err()
		}
	}
	action := engine.InterruptSteer
	if delivery == interruptDeliveryAuto {
		classifyCtx := ctx
		classifyCancel := func() {}
		if steeringID != "" {
			// Stay below the web client's 5-second mutation first-frame timeout so a
			// healthy classifier normally responds before transport fallback begins.
			classifyCtx, classifyCancel = context.WithTimeout(context.WithoutCancel(ctx), 4*time.Second)
		}
		action = engine.ClassifyInterrupt(classifyCtx, fastProvider, classifyText, activity)
		classifyCancel()
	}
	switch action {
	case engine.InterruptCancel:
		err = rt.parkPendingSteering(context.WithoutCancel(ctx), state.sessionID)
		if (state.responseRun == nil || !state.responseRun.cancelRun()) && state.cancel != nil {
			state.cancel()
		}
	case engine.InterruptSteer:
		entry := engine.QueuedSteering{ID: steeringID, Message: msg, DisplayText: displayText, Origin: engine.SteeringOriginForMessage(durableMsg)}
		if len(origins) > 0 {
			entry.Origin = origins[0]
		}
		err = rt.admitSteering(ctx, state, entry, durableMsg)
	}
	rt.completeSteeringCall(steeringID, call, action, err)
	return action, false, err
}

// beginInterrupt runs under interruptMu. A nil state without error means the
// caller should replay an existing call instead of interrupting the active run.
func (rt *serveRuntime) beginInterrupt(ctx context.Context, id, fingerprint string, cancelOnly bool) (*runtimeInterruptState, *runtimeSteeringCall, engine.InterruptActivity, error) {
	var activity engine.InterruptActivity
	state := rt.activeInterrupt
	if !cancelOnly && state != nil {
		if err := state.checkLinkedGuidance(ctx); err != nil {
			return nil, nil, activity, err
		}
	}
	now := time.Now()
	for cachedID, existing := range rt.steeringCalls {
		if !existing.completedAt.IsZero() && now.Sub(existing.completedAt) > runtimeSteeringCallTTL {
			delete(rt.steeringCalls, cachedID)
		}
	}
	if existing := rt.steeringCalls[id]; id != "" && existing != nil {
		if existing.fingerprint != fingerprint {
			return nil, nil, activity, fmt.Errorf("steering id %q was already used for different content", id)
		}
		return nil, existing, activity, nil
	}
	if state == nil {
		return nil, nil, activity, fmt.Errorf("session has no active stream: %w", errSteeringRunFinished)
	}
	var call *runtimeSteeringCall
	if id != "" {
		if rt.steeringCalls == nil {
			rt.steeringCalls = make(map[string]*runtimeSteeringCall)
		}
		call = &runtimeSteeringCall{done: make(chan struct{}), fingerprint: fingerprint}
		rt.steeringCalls[id] = call
	}
	return state, call, engine.InterruptActivity{
		CurrentTask: state.currentTask,
		ToolsRun:    append([]string(nil), state.toolsRun...),
		ProseLen:    state.proseLen,
		ActiveTool:  state.activeTool,
	}, nil
}

func (rt *serveRuntime) admitSteering(ctx context.Context, state *runtimeInterruptState, entry engine.QueuedSteering, durableMsg core.Message) error {
	rt.steeringMutationMu.Lock()
	defer rt.steeringMutationMu.Unlock()
	// Classification may have outlived the authorized turn. Teardown
	// closes done before draining this queue under the same lock.
	select {
	case <-state.done:
		return errSteeringRunFinished
	default:
	}
	if state.removedSteering[entry.ID] {
		return fmt.Errorf("steering %q was removed", entry.ID)
	}
	if rt.engine.SteeringTransitioning() {
		return engine.ErrSteeringTransition
	}
	durableEntry := entry
	durableEntry.Message = durableMsg
	if state.persistPendingSteering != nil {
		if err := state.persistPendingSteering(ctx, durableEntry); err != nil {
			return fmt.Errorf("persist pending steering: %w", err)
		}
	}
	rt.grantUploadedFileReads([]core.Message{durableMsg})
	_, queueStatus := rt.engine.QueueSteeringWithStatus(entry)
	var err error
	switch queueStatus {
	case engine.SteeringQueueTransitioning, engine.SteeringQueueRushOwned, engine.SteeringQueueFollowUpOwned, engine.SteeringQueueCommitted:
		err = fmt.Errorf("steering %q is already %s", entry.ID, queueStatus)
	case engine.SteeringQueueRunFinished:
		err = fmt.Errorf("active run finished before steering %q could be consumed: %w", entry.ID, errSteeringRunFinished)
	}
	if err != nil && state.removePendingSteering != nil {
		state.removePendingSteering(context.WithoutCancel(ctx), entry.ID)
	}
	state.publishSteeringAdmission(durableEntry, err)
	return err
}
