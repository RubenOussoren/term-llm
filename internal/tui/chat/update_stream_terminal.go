package chat

import (
	"context"
	"errors"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/engine"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/ui"
)

func (m *Model) finalizeStreamStats() {
	if m.stats != nil {
		m.stats.Finalize()
	}
}

func (m *Model) handleStreamError(msg streamEventMsg, ev ui.StreamEvent, state *streamCommandBuffer, streamEventStart time.Time) (tea.Model, tea.Cmd, bool, []tea.Cmd, []tea.Cmd) {
	var suspended *engine.SuspendedError
	if errors.As(ev.Err, &suspended) {
		model, command := m.suspendForReload(suspended.Continuation)
		return model, command, true, nil, nil
	}
	m.applyAllPendingCompactionsToUI(msg.generation)
	if ev.Err != nil {
		m.finalizeStreamStats()
		m.setRetryStatus("")
		// Flush any buffered text on error
		if m.smoothBuffer != nil {
			m.flushBufferedStreamText()
			m.smoothBuffer.Reset()
		}
		m.smoothTickPending = false
		// This resets local scheduling state for the next stream.
		// An already in-flight render tick may still arrive and no-op.
		m.streamRenderTickPending = false
		m.preserveStreamingContentOnError()
		errorOutputCmds := m.flushStreamingContentOnErrorToScrollback()
		hadScrollbackOutput := len(errorOutputCmds) > 0
		salvageResult := m.salvageInterruptedAssistantMessage()
		m.resetCurrentReasoning()
		m.streaming = false
		m.restoreSkillAllowedTools()
		m.releaseStreamCancelFunc()
		m.setStreamCancelRequested(false)
		m.err = nil
		var footerCmd tea.Cmd
		if !errors.Is(ev.Err, context.Canceled) {
			_, footerCmd = m.showFooterMessageWithTone(formatStreamErrorFooter(ev.Err), "error")
		}
		// Stream errors are transient status, not durable conversation content.
		// Force the viewport to repaint now so stale streamed rows do not linger
		// until an external resize invalidates Bubble Tea's render cache.
		if m.altScreen {
			m.viewCache.historyValid = false
			m.viewCache.lastViewportView = ""
			m.streamView.InvalidateCompleted()
			m.resetAltScreenStreamingAppendCache()
			m.bumpContentVersion()
		}

		// Clear callbacks and update status
		m.clearStreamCallbacks()
		if m.store != nil && m.sess != nil {
			// Use interrupted for cancellation, error for other failures
			status := session.StatusError
			if errors.Is(ev.Err, context.Canceled) {
				status = session.StatusInterrupted
			}
			ctx := context.Background()
			_ = m.store.UpdateStatus(ctx, m.sess.ID, status)
			if err := m.reloadMessagesFromStore(ctx); err != nil {
				if footerCmd == nil {
					_, footerCmd = m.showFooterMessageWithTone(fmt.Sprintf("Session message reload failed after interruption: %v", err), "error")
				}
			} else {
				m.mergeUnpersistedInterruptedAssistant(salvageResult)
				if cmd := m.loadPersistedSubagentsCmd(); cmd != nil {
					errorOutputCmds = append(errorOutputCmds, cmd)
				}
			}
		}

		m.flushPendingSkillResults()
		if cmd := m.applyPendingStreamModelSwitch(); cmd != nil {
			errorOutputCmds = append(errorOutputCmds, cmd)
		}
		if cmd := m.startNextQueuedMainSkill(); cmd != nil {
			errorOutputCmds = append(errorOutputCmds, cmd)
		}

		if m.streamPerf != nil {
			m.streamPerf.RecordDuration(durationMetricStreamEvent, time.Since(streamEventStart))
			m.streamPerf.EmitSummaryIfActive(time.Now())
		}

		m.restoreStreamComposer()

		titleCmd := m.terminalTitleCmd()
		if m.altScreen {
			// Rush is a continuous handoff, not a failed conversation. A
			// queued ClearScreen can erase the next frame while startup waits.
			if m.steeringHandoff != "" {
				return m, tea.Batch(footerCmd, titleCmd), true, nil, nil
			}
			return m, tea.Batch(tea.ClearScreen, footerCmd, titleCmd), true, nil, nil
		}
		if titleCmd != nil {
			errorOutputCmds = append(errorOutputCmds, titleCmd)
		}
		if footerCmd != nil {
			errorOutputCmds = append(errorOutputCmds, footerCmd)
		}
		if hadScrollbackOutput {
			m.inlineCompletionPending = true
			m.inlineCompletionPendingKey = nil
			errorOutputCmds = append(errorOutputCmds, func() tea.Msg { return inlineCompletionRenderedMsg{} })
		}
		return m, tea.Sequence(errorOutputCmds...), true, nil, nil
	}
	return m, nil, false, state.cmds, state.flushCmds
}

func (m *Model) handleStreamDone(msg streamEventMsg, ev ui.StreamEvent, state *streamCommandBuffer) (tea.Model, tea.Cmd, bool, []tea.Cmd, []tea.Cmd) {
	m.finalizeStreamStats()
	m.applyAllPendingCompactionsToUI(msg.generation)
	m.setRetryStatus("")
	m.currentTokens = ev.Tokens
	m.resetAttemptUsage()

	// Flush any remaining buffered text and mark done
	if m.smoothBuffer != nil {
		m.flushBufferedStreamText()
		m.smoothBuffer.MarkDone()
	}

	m.persistContextEstimate(context.Background())
	m.streaming = false
	m.restoreSkillAllowedTools()
	m.releaseStreamCancelFunc()
	m.setStreamCancelRequested(false)

	// Keep following the answer only if the reader hasn't scrolled away.
	if m.altScreen && m.viewport.AtBottom() {
		m.scrollToBottom = true
	}

	// Clear callbacks
	m.clearStreamCallbacks()

	m.renderFinishedStream(state)
	m.syncFinishedStreamTranscript(state)

	// Reset streaming state
	m.currentResponse.Reset()
	m.resetCurrentReasoning()
	m.currentTokens = 0
	m.webSearchUsed = false
	m.setRetryStatus("")
	// Keep the tracker's completed segments alive after the stream ends.
	// In alt-screen mode the finished turn is shown from completedStream,
	// but the tracker still backs reasoning-header click toggling (via
	// rerenderCompletedStreamFromTracker). The tracker is reset when the
	// next assistant turn starts (sendMessage), so leaving it populated
	// here is render-neutral while preserving click metadata.
	if !m.altScreen {
		m.resetTracker()
	}
	if m.smoothBuffer != nil {
		m.smoothBuffer.Reset()
	}
	m.newlineCompactor = nil
	m.smoothTickPending = false
	// This resets local scheduling state for the next stream.
	// An already in-flight render tick may still arrive and no-op.
	m.streamRenderTickPending = false
	if m.streamPerf != nil {
		m.streamPerf.EmitSummaryIfActive(time.Now())
	}

	m.flushPendingSkillResults()
	if cmd := m.applyPendingStreamModelSwitch(); cmd != nil {
		state.cmds = append(state.cmds, cmd)
	}
	if cmd := m.startNextQueuedMainSkill(); cmd != nil {
		state.cmds = append(state.cmds, cmd)
	}

	// Auto-save session
	state.cmds = append(state.cmds, m.saveSessionCmd())

	// Try to rename random-word handover files to descriptive slugs
	if cmd := m.maybeRenameHandoverCmd(); cmd != nil {
		state.cmds = append(state.cmds, cmd)
	}

	// Generate a short task title for session browsers and live terminal titles.
	if cmd := m.maybeGenerateSessionTitleCmd(); cmd != nil {
		state.cmds = append(state.cmds, cmd)
	}

	m.appendTerminalTitleCmd(&state.cmds)

	if updated, cmd, immediate := m.advanceAutoSendAfterStream(state); immediate {
		return updated, ui.ComposeFlushFirstCommands(state.flushCmds, []tea.Cmd{cmd}), true, nil, nil
	}
	m.restoreStreamComposer()
	return m, nil, false, state.cmds, state.flushCmds
}

func (m *Model) flushBufferedStreamText() {
	if remaining := m.smoothBuffer.FlushAll(); remaining != "" {
		m.currentResponse.WriteString(remaining)
		if m.tracker != nil {
			m.tracker.AddTextSegment(remaining, m.width)
		}
	}
}

func (m *Model) renderFinishedStream(state *streamCommandBuffer) {
	m.commitCurrentReasoningToStream()
	if m.tracker != nil {
		m.tracker.CompleteTextSegments(m.renderMarkdown)
		if m.altScreen && !m.mainRunViewComplete {
			// A reattached tracker may only contain events after the durable prefix.
			// Let the full persisted turn render after the session reload instead.
			m.viewCache.completedStream = ""
			return
		}
		// A pending tool would hide trailing segments, including during later
		// rerenders from the retained tracker when reasoning is toggled.
		m.tracker.ForceCompletePendingTools()
	}
	if m.altScreen {
		if m.tracker != nil {
			// Preserve image/diff positions in the cached turn without duplicating
			// the last assistant message in history.
			m.viewCache.completedStream = m.renderCompletedSegments(m.tracker.CompletedSegments())
			m.bumpContentVersion()
		}
		return
	}

	// Print the remaining content and spacer before the next composer submit.
	var output string
	if m.tracker != nil {
		output = m.tracker.FlushAllRemaining(m.width, 0, m.renderMd).ToPrint
	}
	state.flushCmds = append(state.flushCmds, ui.ScrollbackPrintlnCommands(output, true)...)
	m.inlineCompletionPending = true
	m.inlineCompletionPendingKey = nil
	state.flushCmds = append(state.flushCmds, func() tea.Msg { return inlineCompletionRenderedMsg{} })
}

func (m *Model) syncFinishedStreamTranscript(state *streamCommandBuffer) {
	// Sync in-memory messages with persisted state.
	// Keep full scrollback loaded for live sessions, but recompute the
	// compacted-window prefix so the next LLM request skips old history.
	if m.store != nil {
		ctx := context.Background()
		if err := m.refreshSessionFromStore(ctx); err != nil {
			_, cmd := m.showFooterError(fmt.Sprintf("Session refresh failed after compaction: %v", err))
			state.cmds = append(state.cmds, cmd)
		} else if loadedMsgs, compactionIdx, err := loadSessionMessagesForScrollback(ctx, m.store, m.sess); err != nil {
			_, cmd := m.showFooterError(fmt.Sprintf("Session message reload failed after compaction: %v", err))
			state.cmds = append(state.cmds, cmd)
		} else {
			m.messagesMu.Lock()
			m.messages = loadedMsgs
			m.compactionIdx = compactionIdx
			m.messagesMu.Unlock()
			m.invalidateHistoryCache()
			m.noteTranscriptRev(ctx)
			if cmd := m.loadPersistedSubagentsCmd(); cmd != nil {
				state.cmds = append(state.cmds, cmd)
			}
		}
		_ = m.store.UpdateStatus(ctx, m.sess.ID, session.StatusComplete)
	} else {
		// No store - append locally for in-memory only sessions
		responseContent := m.currentResponse.String()
		if responseContent != "" {
			part := core.Part{Type: core.PartText, Text: responseContent}
			if reasoningContent, reasoningKind, reasoningTitle := m.currentReasoningPartMetadata(); reasoningContent != "" {
				part.ReasoningContent = reasoningContent
				part.ReasoningKind = reasoningKind
				part.ReasoningSummaryTitle = reasoningTitle
			}
			assistantMsg := session.Message{
				SessionID:   m.sess.ID,
				Role:        core.RoleAssistant,
				Parts:       []core.Part{part},
				TextContent: responseContent,
				CreatedAt:   time.Now(),
				Sequence:    len(m.messages),
			}
			m.messages = append(m.messages, assistantMsg)
			m.invalidateHistoryCache()
		}
	}
}

// advanceAutoSendAfterStream reports whether to send or exit instead of
// restoring interactive input.
func (m *Model) advanceAutoSendAfterStream(state *streamCommandBuffer) (tea.Model, tea.Cmd, bool) {
	if m.autoSendQueue == nil {
		return nil, nil, false
	}
	var messageStatsCmd tea.Cmd
	if summary := m.autoSendMessageStats(); summary != "" {
		messageStatsCmd = tea.Println(summary)
	}
	if len(m.autoSendQueue) > 0 {
		// Validate before removing the queue head. A blocked delegation must
		// terminate auto-send instead of dropping input and stalling the queue.
		next := m.autoSendQueue[0]
		if _, err := m.agentMentionDelegationContext(next); err != nil {
			m.err = err
			m.quitting = true
			_, footerCmd := m.showFooterError(err.Error())
			return m, tea.Sequence(messageStatsCmd, footerCmd, tea.Quit), true
		}
		m.textarea.SetValue(next)
		m.updateTextareaHeight()
		model, sendCmd := m.sendMessage(next)
		m.autoSendQueue = m.autoSendQueue[1:]
		return model, tea.Sequence(messageStatsCmd, sendCmd), true
	}
	if m.autoSendExitOnDone {
		// The caller flushes the final response and spacer before quitting.
		m.quitting = true
		if summary := m.exitStatsSummary(); summary != "" {
			return m, m.quitCmd(messageStatsCmd, tea.Println(summary)), true
		}
		return m, m.quitCmd(messageStatsCmd), true
	}
	if messageStatsCmd != nil {
		state.cmds = append(state.cmds, messageStatsCmd)
	}
	m.autoSendQueue = nil
	return nil, nil, false
}

func (m *Model) restoreStreamComposer() {
	m.textarea.Focus()
	// Recover any unconsumed steering, falling back to the visible draft
	// if the engine queue is already empty.
	m.restorePendingSteeringDraft()
	if m.steeringHandoff == "" && len(m.listPendingSteering()) == 0 {
		m.clearPendingSteering()
	}
}
