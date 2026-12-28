package chat

import (
	"testing"

	"github.com/term-llm/term-llm/internal/ui"
)

func TestStreamDoneBlockedAutoSendPreservesQueueHead(t *testing.T) {
	m := newTestChatModel(false)
	m.store = nil
	m.streaming = true
	m.currentResponse.WriteString("final answer")
	m.tracker.AddTextSegment("final answer", m.width)
	m.agentMentionCapability = &fakeAgentMentionCapability{names: []string{"codebase"}}
	const blocked = "ask @agent:unknown-valid"
	m.autoSendQueue = []string{blocked}

	updated, cmd := m.Update(streamEventMsg{event: ui.DoneEvent(0)})
	m = updated.(*Model)
	if cmd == nil || m.streaming || !m.inlineCompletionPending || !m.quitting || m.err == nil {
		t.Fatalf("completion failed to settle and quit: cmd=%v streaming=%v scrollback pending=%v quitting=%v err=%v", cmd != nil, m.streaming, m.inlineCompletionPending, m.quitting, m.err)
	}
	if len(m.autoSendQueue) != 1 || m.autoSendQueue[0] != blocked {
		t.Fatalf("blocked auto-send changed the queue: %v", m.autoSendQueue)
	}
}
