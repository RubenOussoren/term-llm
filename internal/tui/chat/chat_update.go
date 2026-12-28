package chat

import (
	"charm.land/bubbles/v2/cursor"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/ui"
)

// routeChatUpdate handles completion messages and gives overlays first refusal
// on input before routing the remaining messages to the active view.
func (m *Model) routeChatUpdate(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case inlineCompletionRenderedMsg:
		m.inlineCompletionPending = false
		pendingKey := m.inlineCompletionPendingKey
		m.inlineCompletionPendingKey = nil
		if pendingKey != nil {
			return m.handleKeyMsg(*pendingKey)
		}
		return m, nil
	case resizeReflowMsg:
		if msg.generation != m.resizeReflowGeneration {
			return m, nil
		}
		m.resizeReflowPending = false
		m.resizeReflowHadImages = false
		m.resizeReflowRestoreAnchor = !m.resizeReflowWasAtBottom
		if m.resizeReflowWasAtBottom {
			m.scrollToBottom = true
		}
		return m, nil
	case skillRunProgressMsg:
		return m, m.handleSkillRunProgress(msg)
	case skillRunDoneMsg:
		return m, m.handleSkillRunDone(msg)
	case queuedMainSkillRetryMsg:
		return m, m.startNextQueuedMainSkill()
	case sideQuestionEventMsg:
		return m, m.updateSideQuestion(msg)
	case tea.PasteMsg:
		if m.sideQuestion.Visible {
			m.focusSideComposer()
			var cmd tea.Cmd
			m.sideQuestion.Composer, cmd = m.sideQuestion.Composer.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		if m.sideQuestion.Visible {
			return m.handleSideQuestionKey(msg)
		}
	}
	if m.commit != nil {
		switch message.(type) {
		case tea.MouseMsg:
			return m, nil // Do not click or scroll the conversation through the modal.
		case cursor.BlinkMsg:
			if m.commit.Phase != CommitEditing {
				return m, nil
			}
			var cmd tea.Cmd
			m.commit.Message, cmd = m.commit.Message.Update(message)
			return m, cmd
		case commitInspectMsg, commitStageMsg, commitScopeMsg, commitDraftMsg, commitDoneMsg, tea.KeyPressMsg, tea.PasteMsg:
			return m.updateCommit(message)
		}
	}

	// The yolo toggle is global outside the input overlays above, including
	// while streaming or browsing an embedded view.
	if key, ok := message.(tea.KeyPressMsg); ok && m.isYoloToggleKey(key) {
		return m.toggleYoloMode()
	}
	if updated, cmd, handled := m.dispatchSessionUpdate(message); handled {
		return updated, cmd
	}
	if handled, cmd := m.handleMentionMessage(message); handled {
		return m, cmd
	}
	if handled, cmd := m.handleTerminalTitleProviderMsg(message); handled {
		return m, cmd
	}
	return m.dispatchViewUpdate(message)
}

// dispatchSessionUpdate handles run and session changes that no child view owns.
func (m *Model) dispatchSessionUpdate(message tea.Msg) (tea.Model, tea.Cmd, bool) {
	switch msg := message.(type) {
	case agentBarrierNoticeMsg:
		m.applyAgentBarrierNotice(msg)
		return m, nil, true
	case mainRunStartedMsg:
		if msg.generation != m.streamGeneration || msg.sessionID != m.SessionID() {
			return m, nil, true
		}
		m.mainRunID = msg.runID
		m.steeringHandoff = ""
		if !m.chatTurnStopped() {
			m.interruptNotice = ""
		}
		return m, m.attachMainRun(msg.sessionID), true
	case mainRunSubscriberClosedMsg:
		if msg.sessionID != m.SessionID() || msg.runID != m.mainRunID || msg.subscription != m.mainRunSubscription {
			return m, nil, true
		}
		return m, m.attachMainRun(msg.sessionID), true
	case BackgroundRunsMsg:
		if msg.owner != nil && msg.owner != m {
			return m, nil, true
		}
		m.backgroundRunCount = msg.Count
		m.refreshBranchTreeRunActivity()
		return m, m.mainRunStatusCmd(), true
	case sessionSwitchedMsg:
		return handledUpdate(m.handleSessionSwitched(msg))
	case spawnRowObservedMsg:
		return m, m.applySpawnRowObservation(msg), true
	case persistedSubagentsLoadedMsg:
		m.applyPersistedSubagents(msg)
		return m, m.observeActiveSpawnRows(), true
	default:
		return nil, nil, false
	}
}

func (m *Model) dispatchViewUpdate(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Keep the self-scheduling spinner and parent lifecycle handshakes in chat
	// even while a full-screen child owns the rest of the input.
	if _, spinnerTick := msg.(spinner.TickMsg); !spinnerTick && !isParentChatMessage(msg) {
		switch {
		case m.worktreeBrowserMode:
			return m.updateWorktreeBrowserMode(msg)
		case m.resumeBrowserMode:
			return m.updateResumeBrowserMode(msg)
		case m.inspectorMode:
			return m.updateInspectorMode(msg)
		}
	}

	var cmds, flushCmds []tea.Cmd
	updated, dispatchCmd, handled := m.dispatchTerminalUpdate(msg, &cmds)
	if !handled {
		updated, dispatchCmd, handled = m.dispatchFeatureUpdate(msg, &cmds)
	}
	if !handled {
		updated, dispatchCmd, handled = m.dispatchConversationUpdate(msg, &cmds, &flushCmds)
	}
	// A handled message with no replacement model has queued commands and
	// still goes through the normal post-dispatch work.
	if handled && updated != nil {
		return updated, dispatchCmd
	}
	if !m.streaming {
		var cmd tea.Cmd
		m.textarea, cmd = m.textarea.Update(msg)
		if cmd != nil {
			cmds = append(cmds, m.passiveCommand(cmd))
		}
	}
	if cmd := m.maybeScheduleStreamRenderTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	m.appendTerminalTitleCmd(&cmds)
	return m, ui.ComposeFlushFirstCommands(flushCmds, cmds)
}
