package chat

import (
	"context"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
)

// Pending steering owns Up/Down and deletion only in an empty composer.
func (m *Model) handlePendingSteeringKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if len(m.pendingSteering) == 0 || strings.TrimSpace(m.textarea.Value()) != "" || len(m.images) != 0 || len(m.files) != 0 {
		return false, nil
	}
	switch msg.String() {
	case "up":
		if m.selectedSteering < 0 {
			m.selectedSteering = len(m.pendingSteering) - 1
		} else {
			m.selectedSteering = max(0, m.selectedSteering-1)
		}
	case "down":
		if m.selectedSteering >= 0 && m.selectedSteering < len(m.pendingSteering)-1 {
			m.selectedSteering++
		} else {
			m.selectedSteering = -1
		}
	case "delete", "backspace":
		if m.selectedSteering < 0 {
			return false, nil
		}
		notice := "That message can no longer be removed."
		if m.cancelSelectedPendingSteering() {
			notice = "Queued message removed."
		}
		_, cmd := m.showFooterMuted(notice)
		return true, cmd
	default:
		return false, nil
	}
	return true, nil
}

func (m *Model) handleChatCancelKey() (tea.Model, tea.Cmd) {
	// Rush takes precedence over Stop; neither should clear the local draft.
	if m.steeringHandoff == "" && !m.isStreamCancelRequested() && m.streaming &&
		len(m.pendingSteering) > 0 && m.mainRunManager != nil && m.engine != nil && m.engine.SteeringAvailability().CanRush {
		return m.rushPendingSteering()
	}
	if stopped, cmd := m.cancelActiveForInterrupt(); stopped {
		return m, cmd
	}
	if !m.currentChatStop().Settled() {
		return m, nil
	}
	if m.selection.Active {
		m.selection = Selection{}
	} else if m.directShellComposerActive() || m.textarea.Value() != "" {
		m.setTextareaValue("")
		m.pasteChunks = nil
	}
	return m, nil
}

func (m *Model) handleChatExpandKey() {
	// A paste placeholder under the cursor takes precedence over tool details.
	if m.expandPastePlaceholderAtCursor() {
		return
	}
	wasAtBottom := m.altScreen && m.viewport.AtBottom()
	oldYOffset := 0
	if m.altScreen {
		oldYOffset = m.viewport.YOffset()
	}
	m.toolsExpanded = !m.toolsExpanded
	// Reset per-call overrides so all rows use the new global fallback.
	m.streamView.Clear()
	m.setReasoningDetailsExpanded(m.toolsExpanded)
	if m.chatRenderer != nil {
		m.chatRenderer.SetToolsExpanded(m.toolsExpanded)
	}
	if m.tracker != nil {
		m.tracker.SetExpanded(m.toolsExpanded)
		m.rerenderCommittedReasoningSegments()
		m.rerenderCompletedStreamFromTracker()
	}
	m.viewCache.lastTrackerVersion = 0
	m.viewCache.lastSetContentAt = time.Time{}
	m.resetAltScreenStreamingAppendCache()
	m.bumpContentVersion()
	if !m.altScreen {
		return
	}
	if wasAtBottom {
		m.scrollToBottom = true
	} else {
		m.viewport.SetYOffset(oldYOffset)
	}
}

func (m *Model) handleChatViewportKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if !m.altScreen {
		return false, nil
	}
	switch {
	// A failed jump does not consume the binding.
	case key.Matches(msg, m.keyMap.PreviousMessage) && m.jumpUserMessage(-1):
		return true, nil
	case key.Matches(msg, m.keyMap.NextMessage) && m.jumpUserMessage(1):
		return true, nil
	case key.Matches(msg, m.keyMap.PageUp):
		loadCmd := m.loadOlderScrollbackPrefix(context.Background())
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return true, tea.Batch(loadCmd, cmd)
	case key.Matches(msg, m.keyMap.PageDown):
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return true, cmd
	}

	// Unlike paging, single-step scroll keys yield to a draft when idle.
	if !m.streaming && (m.directShellComposerActive() || m.textarea.Value() != "") {
		return false, nil
	}
	scrollAmount := 1
	if m.streaming && !m.viewport.AtBottom() {
		scrollAmount = 5
	}
	switch {
	case key.Matches(msg, m.keyMap.HistoryUp):
		loadCmd := m.loadOlderScrollbackPrefix(context.Background())
		m.viewport.ScrollUp(scrollAmount)
		return true, loadCmd
	case key.Matches(msg, m.keyMap.HistoryDown):
		m.viewport.ScrollDown(scrollAmount)
		return true, nil
	default:
		return false, nil
	}
}
