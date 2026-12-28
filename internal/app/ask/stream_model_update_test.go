package ask

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/tools"
)

func TestAskStreamUpdateRevealsToolsAfterLastBoundaryAck(t *testing.T) {
	model := newAskStreamModel()
	updated, firstAck := model.Update(askToolStartMsg{CallID: "read", Name: "read_file"})
	model = updated.(askStreamModel)
	updated, lastAck := model.Update(askToolStartMsg{CallID: "prompt", Name: tools.AskUserToolName})
	model = updated.(askStreamModel)
	if firstAck == nil || lastAck == nil {
		t.Fatal("each tool start should return a boundary acknowledgement")
	}

	updated, wave := model.Update(firstAck())
	model = updated.(askStreamModel)
	if wave != nil || model.pendingBoundaryFlushes != 1 {
		t.Fatal("the first acknowledgement revealed or animated tools before the last boundary")
	}

	updated, wave = model.Update(lastAck())
	model = updated.(askStreamModel)
	if wave == nil || model.pendingBoundaryFlushes != 0 {
		t.Fatal("the last acknowledgement should reveal tools and animate the pending read")
	}
}

func TestAskStreamUpdatePreparesExternalPrompt(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  func(chan<- struct{}) tea.Msg
	}{
		{"ask_user", func(done chan<- struct{}) tea.Msg { return askFlushBeforeAskUserMsg{Done: done} }},
		{"approval", func(done chan<- struct{}) tea.Msg { return askFlushBeforeApprovalMsg{Done: done} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := newAskStreamModel()
			updated, _ := model.Update(askContentMsg("Keep this context visible."))
			model = updated.(askStreamModel)

			done := make(chan struct{})
			updated, ready := model.Update(tc.msg(done))
			model = updated.(askStreamModel)
			if ready == nil || !model.pausedForExternalUI {
				t.Fatal("preparing the prompt should pause the spinner and return a readiness command")
			}
			select {
			case <-done:
				t.Fatal("prompt signaled ready before its flush command")
			default:
			}
			ready()
			select {
			case <-done:
			default:
				t.Fatal("flush command did not signal that the prompt is ready")
			}
		})
	}
}
