package engine

import (
	"context"
	"encoding/json"
	"io"
	"strings"

	"github.com/term-llm/term-llm/internal/llm/core"
	corestream "github.com/term-llm/term-llm/internal/llm/core/stream"

	internalreasoning "github.com/term-llm/term-llm/internal/reasoning"
	"github.com/term-llm/term-llm/internal/runtimeoutput"
)

// attemptOutput accumulates the provider-visible assistant message in both the
// simple and tool-enabled loops. Never copy it after writing to its builders.
type attemptOutput struct {
	textBuilder               strings.Builder
	reasoningBuilder          strings.Builder
	reasoningTextItemID       string
	reasoningItemID           string
	reasoningEncryptedContent string
	reasoningSummaryParts     []string
	reasoningKind             core.ReasoningKind
	providerReplayParts       []core.Part
}

func (t *attemptOutput) appendReasoningDelta(event *core.Event) {
	internalreasoning.AppendStreamItemText(&t.reasoningBuilder, &t.reasoningTextItemID, event.Text, event.ReasoningItemID)
	if event.Text != "" {
		t.reasoningKind = core.MergeReasoningKind(t.reasoningKind, event.ReasoningKind)
	}
	if len(event.ReasoningSummaryParts) > 0 {
		t.reasoningSummaryParts = append([]string(nil), event.ReasoningSummaryParts...)
		t.reasoningKind = core.MergeReasoningKind(t.reasoningKind, core.ReasoningKindSummary)
	}
	if event.ReasoningItemID != "" {
		t.reasoningItemID = event.ReasoningItemID
	}
	if event.ReasoningEncryptedContent != "" {
		t.reasoningEncryptedContent = event.ReasoningEncryptedContent
		t.reasoningKind = core.MergeReasoningKind(t.reasoningKind, event.ReasoningKind)
	}
}

// simpleScratchpad holds one uncommitted provider attempt. Discardable output
// includes things that don't count as assistant content, such as usage events.
type simpleScratchpad struct {
	attemptOutput
	metrics              core.TurnMetrics
	done                 core.Event
	hasDiscardableOutput bool
}

func (e *Engine) runSimpleScratchpad(ctx context.Context, req core.Request, send corestream.Sender) error {
	turnCallback := e.getTurnCallback()
	snapshotCallback := e.getSnapshotCallback()
	var scratch simpleScratchpad
	var stream core.Stream
	var priorErr error
	for retry := 0; ; retry++ {
		e.applyPendingServiceTier(&req)
		providerReq := e.prepareProviderRequest(req)
		e.ClearInlineFlush()
		var err error
		stream, err = e.provider.Stream(ctx, providerReq)
		if err != nil {
			return err
		}
		e.rememberTurnRequest(req)

		scratch = simpleScratchpad{done: core.Event{Type: core.EventDone}}
		failed, sendErr := e.readSimpleScratchpad(ctx, stream, req.DebugRaw, send, &scratch, snapshotCallback)
		_ = stream.Close()
		if sendErr != nil {
			return sendErr
		}
		if failed == nil {
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if retry >= defaultUncommittedStreamMaxRetries || !isUncommittedReplayableStreamError(failed) {
			return failed
		}
		priorErr = failed
		if scratch.hasDiscardableOutput {
			if err := send.Send(core.Event{Type: core.EventAttemptDiscard}); err != nil {
				return err
			}
		}
		attempt := retry + 1
		if err := send.Send(core.Event{Type: core.EventRetry, RetryAttempt: attempt, RetryMaxAttempts: defaultUncommittedStreamMaxRetries}); err != nil {
			return err
		}
		runtimeoutput.Debug("retrying failed uncommitted model stream", "attempt", attempt, "error", failed)
	}

	hasContent := scratch.hasContent()
	if priorErr != nil && !hasContent && !scratch.done.HasFinalAnswer {
		return priorErr
	}
	if !req.Ephemeral {
		core.ObserveStreamModelSelection(ctx, req.SessionID, stream)
	}
	if turnCallback != nil && hasContent {
		finalMsg := scratch.assistantMessage(true)
		cbCtx, cancel := callbackContext(ctx)
		_ = turnCallback(cbCtx, 0, []core.Message{finalMsg}, scratch.metrics)
		cancel()
	}
	return send.Send(scratch.done)
}

// Only upstream failures are eligible for replay; a downstream send failure
// terminates the run immediately. The caller closes the stream in either case.
func (e *Engine) readSimpleScratchpad(ctx context.Context, stream core.Stream, debugRaw bool, send corestream.Sender, scratch *simpleScratchpad, snapshotCallback AssistantSnapshotCallback) (failed, sendErr error) {
	for {
		if err := e.consumeChaosFailure(); err != nil {
			return err, nil
		}
		event, err := stream.Recv()
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return err, nil
		}
		if event.Type == core.EventError && event.Err != nil {
			return event.Err, nil
		}
		if debugRaw {
			env.debugRawEvent(true, event)
		}
		switch event.Type {
		case core.EventTextDelta:
			if event.Text != "" {
				scratch.textBuilder.WriteString(event.Text)
			}
			scratch.hasDiscardableOutput = true
		case core.EventReasoningDelta:
			scratch.appendReasoningDelta(&event)
			scratch.hasDiscardableOutput = true
		case core.EventUsage:
			if event.Use != nil {
				scratch.metrics.AddUsage(*event.Use)
			}
			scratch.hasDiscardableOutput = true
		case core.EventImageGenerated:
			scratch.hasDiscardableOutput = true
		case core.EventToolActivity:
			scratch.recordToolActivity(ctx, event.ToolActivity, snapshotCallback)
			continue
		case core.EventProviderReplay:
			if event.ProviderReplay != nil && len(event.ProviderReplay.Raw) > 0 {
				replay := core.CloneProviderReplayItem(event.ProviderReplay)
				scratch.providerReplayParts = append(scratch.providerReplayParts, core.Part{Type: core.PartProviderReplay, ProviderReplay: replay})
				scratch.hasDiscardableOutput = true
			}
			continue
		case core.EventDone:
			// The engine emits one done event after committing the scratchpad.
			scratch.done = event
			continue
		default:
			e.observeReportedContext(event)
		}
		if err := send.Send(event); err != nil {
			return nil, err
		}
	}
}

func (s *simpleScratchpad) recordToolActivity(ctx context.Context, activity *core.ToolActivity, snapshotCallback AssistantSnapshotCallback) {
	if activity == nil {
		return
	}
	s.providerReplayParts = upsertToolActivityPart(s.providerReplayParts, activity)
	s.hasDiscardableOutput = true
	if snapshotCallback == nil {
		return
	}
	msg := s.assistantMessage(false)
	cbCtx, cancel := callbackContext(ctx)
	_ = snapshotCallback(cbCtx, 0, msg)
	cancel()
}

func (s *simpleScratchpad) hasContent() bool {
	return s.textBuilder.Len() > 0 || s.reasoningBuilder.Len() > 0 || len(s.reasoningSummaryParts) > 0 ||
		s.reasoningItemID != "" || s.reasoningEncryptedContent != "" || len(s.providerReplayParts) > 0
}

func (s *simpleScratchpad) assistantMessage(keepEmptyTextPart bool) core.Message {
	msg := buildAssistantMessageWithReasoningMetadata(s.textBuilder.String(), nil, s.reasoningBuilder.String(),
		s.reasoningSummaryParts, s.reasoningItemID, s.reasoningEncryptedContent, s.reasoningKind)
	// For replay-only output, the final callback retains the historical empty
	// text part, while snapshots report only the activity and replay parts.
	if keepEmptyTextPart && len(msg.Parts) == 0 {
		msg.Parts = []core.Part{{Type: core.PartText}}
	}
	return attachProviderReplayParts(msg, s.providerReplayParts)
}

func attachProviderReplayParts(msg core.Message, parts []core.Part) core.Message {
	seenActivities := make(map[string]struct{})
	for _, part := range parts {
		if part.Type != core.PartToolActivity || part.ToolActivity == nil {
			continue
		}
		activity := core.CloneToolActivity(part.ToolActivity)
		key := activity.ID + "\x00" + activity.Name
		if _, seen := seenActivities[key]; seen {
			continue
		}
		seenActivities[key] = struct{}{}
		msg.Parts = append(msg.Parts, core.Part{Type: core.PartToolActivity, ToolActivity: activity})
	}
	msg.Parts = append(msg.Parts, cloneProviderReplayParts(parts)...)
	return msg
}

func upsertToolActivityPart(parts []core.Part, activity *core.ToolActivity) []core.Part {
	if activity == nil {
		return parts
	}
	for i := range parts {
		if parts[i].Type == core.PartToolActivity && parts[i].ToolActivity != nil &&
			parts[i].ToolActivity.ID == activity.ID && parts[i].ToolActivity.Name == activity.Name {
			parts[i].ToolActivity = core.CloneToolActivity(activity)
			return parts
		}
	}
	return append(parts, core.Part{Type: core.PartToolActivity, ToolActivity: core.CloneToolActivity(activity)})
}

func cloneProviderReplayParts(parts []core.Part) []core.Part {
	if len(parts) == 0 {
		return nil
	}
	out := make([]core.Part, 0, len(parts))
	for _, part := range parts {
		switch part.Type {
		case core.PartProviderReplay:
			if part.ProviderReplay != nil && len(part.ProviderReplay.Raw) > 0 {
				out = append(out, core.Part{Type: core.PartProviderReplay, ProviderReplay: core.CloneProviderReplayItem(part.ProviderReplay)})
			}
		case core.PartDiscoveryCall:
			if part.DiscoveryCall != nil {
				call := *part.DiscoveryCall
				call.Arguments = append(json.RawMessage(nil), part.DiscoveryCall.Arguments...)
				out = append(out, core.Part{Type: core.PartDiscoveryCall, DiscoveryCall: &call})
			}
		case core.PartDiscoveryOutput:
			if part.DiscoveryOutput != nil {
				out = append(out, core.Part{Type: core.PartDiscoveryOutput, DiscoveryOutput: core.CloneToolDiscoveryOutput(part.DiscoveryOutput)})
			}
		}
	}
	return out
}

func collectToolDiscoveryReplay(messages []core.Message) []core.Part {
	var replay []core.Part
	for _, message := range messages {
		for _, part := range message.Parts {
			if part.Type != core.PartDiscoveryCall && part.Type != core.PartDiscoveryOutput {
				continue
			}
			if cloned, ok := core.ClonePart(part); ok {
				replay = append(replay, cloned)
			}
		}
	}
	return replay
}

func restoreToolDiscoveryReplay(messages []core.Message, replay []core.Part) []core.Message {
	if len(replay) == 0 {
		return messages
	}
	cleaned := make([]core.Message, 0, len(messages)+1)
	for _, message := range messages {
		copyMessage := message
		copyMessage.Parts = copyMessage.Parts[:0]
		for _, part := range message.Parts {
			if part.Type != core.PartDiscoveryCall && part.Type != core.PartDiscoveryOutput {
				copyMessage.Parts = append(copyMessage.Parts, part)
			}
		}
		if len(copyMessage.Parts) > 0 {
			cleaned = append(cleaned, copyMessage)
		}
	}
	insertAt := len(cleaned)
	for i := len(cleaned) - 1; i >= 0; i-- {
		if cleaned[i].Role == core.RoleUser {
			insertAt = i
			break
		}
	}
	replayMessage := core.Message{Role: core.RoleAssistant, Parts: core.CloneParts(replay)}
	cleaned = append(cleaned, core.Message{})
	copy(cleaned[insertAt+1:], cleaned[insertAt:])
	cleaned[insertAt] = replayMessage
	return cleaned
}
