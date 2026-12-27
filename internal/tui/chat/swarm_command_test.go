package chat

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	runpkg "github.com/term-llm/term-llm/internal/run"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/skills"
	"github.com/term-llm/term-llm/internal/ui"
)

func TestSwarmCommandBareHelpAndCompletion(t *testing.T) {
	m := newTestChatModel(true)
	m.setTextareaValue("/swa")
	m.completions.Show()
	m.updateCompletions()
	if selected := m.completions.Selected(); selected == nil || selected.Name != "swarm" {
		t.Fatalf("/swa completion = %#v, want swarm", selected)
	}
	_, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := strings.TrimSpace(m.textarea.Value()); got != "/swarm" || m.streaming || m.userMessageCount() != 0 {
		t.Fatalf("completion should insert /swarm without submitting: draft=%q streaming=%v", got, m.streaming)
	}
	_, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	help := ui.StripANSI(m.footerMessage + " " + m.dialog.title + " " + m.dialog.Content())
	for _, want := range []string{"/swarm <task>", "10 workers", "current model", "tokens"} {
		if !strings.Contains(help, want) {
			t.Errorf("bare help %q is missing %q", help, want)
		}
	}
	if m.streaming || m.userMessageCount() != 0 {
		t.Fatal("bare help admitted a user turn")
	}

	m = newTestChatModel(true)
	_, _ = m.ExecuteCommand("/swa review the diff")
	if m.streaming || m.userMessageCount() != 0 {
		t.Fatal("a resolved /swa prefix opted in to /swarm")
	}
}

func TestSwarmBareHelpWhileStreaming(t *testing.T) {
	m := newTestChatModel(true)
	m.streaming = true
	m.setTextareaValue("/SWARM ")
	_, _ = m.handleStreamingSend()
	if !strings.Contains(m.dialog.title+m.dialog.Content()+m.footerMessage, "10 workers") || len(m.listPendingSteering()) != 0 || !m.streaming {
		t.Fatal("bare /swarm should show local help during a run without steering or stopping it")
	}
}

func TestSwarmCommandMultilineContinuation(t *testing.T) {
	m := newTestChatModel(true)
	m.setTextareaValue(`/swarm review\`)
	_, _ = m.handleIdleSend()
	if m.streaming || m.userMessageCount() != 0 || m.textarea.Value() != "/swarm review\n" {
		t.Fatalf("backslash should continue the command, not send: draft=%q streaming=%v", m.textarea.Value(), m.streaming)
	}
}

func TestSwarmCommandRefusesBusyTurns(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy func(*Model)
	}{
		{"branch notes", func(m *Model) { m.branchPathNotesRequest = &BranchPathNotesRequest{} }},
		{"pending model switch", func(m *Model) { m.pendingStreamModelSwitch = &pendingStreamModelSwitch{} }},
		{"reload continuation", func(m *Model) { m.reloadContinuation = &core.Continuation{} }},
		{"steering handoff", func(m *Model) { m.steeringHandoff = "handoff" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestChatModel(true)
			tc.busy(m)
			const draft = "/SWARM review the diff"
			m.setTextareaValue(draft)
			_, _ = m.handleIdleSend()
			if m.streaming || m.userMessageCount() != 0 || m.textarea.Value() != draft || !strings.Contains(m.footerMessage, "new turn") {
				t.Fatalf("busy /swarm was not refused with its draft intact: draft=%q footer=%q streaming=%v", m.textarea.Value(), m.footerMessage, m.streaming)
			}
		})
	}
}

func TestSwarmCommandRejectsMissingProviderKey(t *testing.T) {
	m := newTestChatModel(true)
	m.providerKey, m.sess.ProviderKey = "", ""
	const draft = "/swarm review the diff"
	m.setTextareaValue(draft)
	_, _ = m.handleIdleSend()
	if m.streaming || m.userMessageCount() != 0 || m.textarea.Value() != draft || !strings.Contains(m.footerMessage, "provider") {
		t.Fatalf("missing provider key should not fall back to the display name: footer=%q streaming=%v", m.footerMessage, m.streaming)
	}
}

func TestSwarmCommandIsNotStreamingSteering(t *testing.T) {
	m := newTestChatModel(true)
	m.SetSkillsSetup(&skills.Setup{Registry: chatTestSkillRegistry(t, map[string]string{
		"swarm": "---\nname: swarm\ndescription: Colliding skill\n---\nSkill body\n",
	})})
	m.streaming = true
	m.engine.BeginSteeringRunForTest(true)
	const draft = "/SWARM\nreview \"staged files\""
	m.setTextareaValue(draft)
	m.images = []ImageAttachment{{Data: []byte("kept attachment")}}
	_, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.textarea.Value() != draft || len(m.images) != 1 || !strings.Contains(m.footerMessage, "new turn") || m.userMessageCount() != 0 || len(m.listPendingSteering()) != 0 {
		t.Fatalf("streaming /swarm changed the draft or queued guidance: draft=%q images=%d footer=%q queue=%+v", m.textarea.Value(), len(m.images), m.footerMessage, m.listPendingSteering())
	}

	const ordinary = "/swarmish is just guidance"
	m.setTextareaValue(ordinary)
	_, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	if pending := m.listPendingSteering(); len(pending) != 1 || pending[0].DisplayText != ordinary {
		t.Fatalf("ordinary steering not queued: %+v", pending)
	}
}

func TestSwarmCommandRunnerIsOneShot(t *testing.T) {
	m := newSwarmFlowTestModel(t)
	m.providerKey, m.providerName, m.modelName = "custom-provider", "display provider", "mock-model-high"
	m.SetSkillsSetup(&skills.Setup{Registry: chatTestSkillRegistry(t, map[string]string{
		"swarm": "---\nname: swarm\ndescription: Colliding skill\n---\nSkill body\n",
	})})
	runner := &capturingChatRunner{requests: make(chan runpkg.Request, 1)}
	m.SetRunner(runner)
	const invocation = "/SwArM\nreview \"staged  files\"\nwith the attachment"
	for _, tc := range []struct {
		text, selector string
		attach, paste  bool
	}{
		{invocation, "custom-provider:mock-model-high", true, false},
		{"/swarmish review the diff", "", false, false},
		{"Use /swarm later, not now", "", false, false},
		{"/swarm only inside a collapsed paste", "", false, true},
		{"", "", true, false},
	} {
		draft := tc.text
		if tc.paste {
			draft = pastePlaceholder(1, tc.text)
			m.pasteChunks = map[int]string{1: tc.text}
		}
		m.setTextareaValue(draft)
		if tc.selector != "" {
			// The popup must route the exact typed draft, not rebuild it from
			// the selected completion (which would lose the newline separator).
			m.completions.SetItems([]Command{{Name: "swarm"}})
			m.completions.Show()
		}
		if tc.attach {
			m.images = []ImageAttachment{{Data: []byte("fixture"), MediaType: "image/png"}}
		}
		_, cmd := m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
		if !m.streaming || len(m.messages) == 0 || (tc.text != "" && m.messages[len(m.messages)-1].TextContent != tc.text) {
			t.Fatalf("user invocation not visible as entered: %q, footer=%q", tc.text, m.footerMessage)
		}
		if event := finishSwarmTestTurn(t, m, cmd); event.Type != ui.StreamEventDone {
			t.Fatalf("runner did not finish: %v", event.Err)
		}
		select {
		case req := <-runner.requests:
			if req.SwarmModel != tc.selector {
				t.Errorf("SwarmModel for %q = %q, want %q", tc.text, req.SwarmModel, tc.selector)
			}
			if len(req.Messages) == 0 {
				t.Fatal("runner did not receive a user message")
			}
			last := req.Messages[len(req.Messages)-1]
			if last.Role != core.RoleUser || core.MessageText(last) != tc.text {
				t.Errorf("runner user message = %q (%s), want %q", core.MessageText(last), last.Role, tc.text)
			}
			if tc.attach && !slices.ContainsFunc(last.Parts, func(p core.Part) bool {
				return p.Type == core.PartImage && p.ImageData != nil && p.ImageData.Base64 == "Zml4dHVyZQ=="
			}) {
				t.Error("/swarm attachment did not reach the runner")
			}
		default:
			t.Fatal("runner did not capture a request")
		}
	}
}

func TestSwarmCommandDirectAdmissionKeepsInvocationVisible(t *testing.T) {
	m := newSwarmFlowTestModel(t)
	p := m.provider.(*mockprovider.MockProvider).AddTextResponse("normal reply")
	const invocation = "/swarm review the diff"
	m.setTextareaValue(invocation)
	_, cmd := m.handleIdleSend()
	if event := finishSwarmTestTurn(t, m, cmd); event.Type != ui.StreamEventError || event.Err == nil ||
		!strings.Contains(event.Err.Error(), "/swarm") || !strings.Contains(event.Err.Error(), "No workers started") {
		t.Fatalf("unavailable /swarm inferred or did not explain refusal: %+v", event)
	}
	if len(p.RecordedRequests()) != 0 || !slices.ContainsFunc(m.messages, func(msg session.Message) bool {
		return msg.Role == core.RoleUser && msg.TextContent == invocation
	}) {
		t.Fatalf("refusal reached inference or lost the admitted invocation: %+v", m.messages)
	}

	m.setTextareaValue("ordinary follow-up")
	_, cmd = m.handleIdleSend()
	if event := finishSwarmTestTurn(t, m, cmd); event.Type != ui.StreamEventDone || len(p.RecordedRequests()) != 1 {
		t.Fatalf("ordinary message after refused /swarm failed to infer normally: %+v", event)
	}
}

func newSwarmFlowTestModel(t *testing.T) *Model {
	t.Helper()
	m := newTestChatModel(true)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	m.SetRootContext(ctx)
	return m
}

// Run only the stream command from the alt-screen submission batch, then
// deliver provider events without running timers or terminal-print commands.
func finishSwarmTestTurn(t *testing.T, m *Model, cmd tea.Cmd) ui.StreamEvent {
	t.Helper()
	if cmd == nil {
		t.Fatal("send did not schedule a turn")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) == 0 {
		t.Fatal("send did not schedule a stream batch")
	}
	msg := batch[0]()
	for {
		streamMsg, ok := msg.(streamEventMsg)
		if !ok {
			t.Fatalf("expected stream event, got %T", msg)
		}
		event := streamMsg.event
		if event.Type == ui.StreamEventDone || event.Type == ui.StreamEventError {
			select {
			case <-m.streamDone:
			case <-time.After(3 * time.Second):
				t.Fatal("stream did not settle")
			}
			_, _ = m.Update(msg)
			return event
		}
		_, _ = m.Update(msg)
		msg = m.listenForStreamEventsSync(m.streamGeneration)
	}
}
