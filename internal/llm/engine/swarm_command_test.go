package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/codemode"
	"github.com/term-llm/term-llm/internal/llm/core"
	corestream "github.com/term-llm/term-llm/internal/llm/core/stream"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

const swarmCommandMarker = "/swarm — for the following user request only"

type swarmCommandControlTool struct{ codeSwarmNativeTool }

func (swarmCommandControlTool) IsCodeModeLifecycleTool() bool { return true }

func installSwarmCommandTools(t *testing.T, e *Engine, run func(context.Context, json.RawMessage) (core.ToolOutput, error)) {
	t.Helper()
	codeSwarmInstall(t, e, run)
	for _, name := range []string{codemode.ExecToolName, codemode.WaitToolName, codemode.CancelToolName} {
		must.NoErr(t, e.RegisterTool(swarmCommandControlTool{codeSwarmNativeTool{codeTestTool{name: name, run: func(ctx context.Context, args json.RawMessage) (core.ToolOutput, error) {
			if name != codemode.ExecToolName {
				return core.ToolOutput{}, fmt.Errorf("unexpected call to %s", name)
			}
			var input struct{ Code string }
			if err := json.Unmarshal(args, &input); err != nil {
				return core.ToolOutput{}, err
			}
			controller := core.CodeModeControllerFromContext(ctx)
			if controller == nil {
				return core.ToolOutput{}, fmt.Errorf("missing code mode controller")
			}
			result, err := controller.ExecCodeMode(ctx, input.Code, "test swarm", 8*time.Second, 0)
			if err == nil && (result.IsError || result.Status != "completed") {
				err = fmt.Errorf("script %s: %s", result.Status, result.Error)
			}
			return core.TextOutput(partsText(result)), err
		}}}}))
	}
}

func swarmCommandPromptIndex(messages []core.Message) int {
	return slices.IndexFunc(messages, func(msg core.Message) bool {
		return strings.Contains(core.MessageText(msg), swarmCommandMarker)
	})
}

func requireAnchoredSwarmCommand(t *testing.T, messages []core.Message, invocation core.Message) string {
	t.Helper()
	index := swarmCommandPromptIndex(messages)
	if index < 0 || index+1 >= len(messages) || swarmCommandPromptIndex(messages[index+1:]) >= 0 {
		t.Fatalf("want exactly one launch instruction followed by the invocation, got %q", messageTexts(core.Request{Messages: messages}))
	}
	instruction := messages[index]
	if instruction.Role != core.RoleDeveloper || !instruction.RequestOnly || !reflect.DeepEqual(messages[index+1], invocation) {
		t.Fatalf("swarm instruction was not request-only developer policy immediately before the unchanged invocation: %q", messageTexts(core.Request{Messages: messages}))
	}
	return core.MessageText(instruction)
}

func runSwarmCommandRequest(t *testing.T, e *Engine, req core.Request) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := e.Stream(ctx, req)
	if err != nil {
		return err
	}
	defer stream.Close()
	return drainStreamErr(t, stream)
}

type swarmCommandRecords map[string][]byte

func (r swarmCommandRecords) LoadSessionRecord(_ context.Context, sessionID, name string) ([]byte, error) {
	return r[sessionID+"/"+name], nil
}

func (r swarmCommandRecords) SaveSessionRecord(_ context.Context, sessionID, name string, data []byte) error {
	r[sessionID+"/"+name] = data
	return nil
}

func TestSwarmCommandAnchorsActualProviderRequests(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	const selector = "custom-provider:new-model-high"
	const steering = "Only include findings with evidence."
	const script = `return await swarm.run({model: 'custom-provider:new-model-high', agents:[{agent:'developer',prompt:'inspect'}]});`
	provider := mockprovider.NewMockProvider("Provider display name").
		AddTextResponse("ready").
		AddToolCall("launch", codemode.ExecToolName, map[string]any{"code": script}).
		AddTextResponse("findings").
		AddTextResponse("ordinary follow-up")
	e := NewEngine(provider, nil)
	t.Cleanup(e.CloseCodeMode)
	records := make(swarmCommandRecords)
	e.SetSessionRecords(records)
	var launches atomic.Int32
	installSwarmCommandTools(t, e, func(_ context.Context, args json.RawMessage) (core.ToolOutput, error) {
		launches.Add(1)
		var plan struct{ Model string }
		if err := json.Unmarshal(args, &plan); err != nil || plan.Model != selector {
			return core.ToolOutput{}, fmt.Errorf("unexpected swarm plan: %s", args)
		}
		if _, status := e.QueueSteeringWithStatus(QueuedSteering{ID: "proof", Message: core.UserText(steering), Origin: SteeringOriginUser}); status != SteeringQueueQueued {
			t.Errorf("steering status = %q, want %q", status, SteeringQueueQueued)
		}
		return core.ToolOutput{Programmatic: json.RawMessage(`{"status":"completed"}`)}, nil
	})

	req := core.Request{Model: "old-model", SessionID: "swarm-command", MaxTurns: 5, Tools: e.Tools().AllSpecs()}
	req.Messages = []core.Message{core.UserText("/swarm appears in this history without the opt-in.")}
	must.NoErr(t, runSwarmCommandRequest(t, e, req))

	invocation := core.UserImageMessageWithPath("image/png", "aW1n", "", "/SWARM review \"this diff\"\nDon't change anything.")
	var persisted []core.Message
	e.SetTurnCompletedCallback(func(_ context.Context, _ int, msgs []core.Message, _ core.TurnMetrics) error {
		persisted = append(persisted, msgs...)
		return nil
	})
	req.Model, req.SwarmModel = "new-model-high", selector
	req.TurnContext.Terminal = "Existing session instructions that should precede the command pair."
	req.Messages = append(req.Messages, core.AssistantText("ready"), invocation)
	must.NoErr(t, runSwarmCommandRequest(t, e, req))

	requests := provider.RecordedRequests()
	if len(requests) != 3 || launches.Load() != 1 {
		t.Fatalf("provider calls = %d, swarm launches = %d; want 3, 1", len(requests), launches.Load())
	}
	before, first, steered := requests[0], requests[1], requests[2]
	if cells := e.CodeModeCells(req.SessionID); len(cells) != 1 || cells[0].SpawnToolCallID != "launch" {
		t.Fatalf("expected only the model's cell, not an automatic help cell: %+v", cells)
	}
	if swarmCommandPromptIndex(before.Messages) >= 0 {
		t.Fatal("slash text activated the command without the opt-in")
	}
	prompt := requireAnchoredSwarmCommand(t, first.Messages, invocation)
	if first.Model != req.Model || !strings.Contains(prompt, `to "`+selector+`".`) || !strings.Contains(prompt, "Use 10 workers, excluding yourself, in one wave.") {
		t.Errorf("command did not use selected coordinator model and explicit worker default %q: model=%q, prompt=%q", selector, first.Model, prompt)
	}
	if help, _, ok := strings.Cut(prompt, "\n\n"+swarmCommandMarker); !ok || help != codemode.SwarmHelp(17) {
		t.Error("injected help is not the live renderer's overview for the fixture's host limit")
	}
	if got := requireAnchoredSwarmCommand(t, steered.Messages, invocation); got != prompt {
		t.Error("launch instruction changed after steering")
	}
	if !slices.ContainsFunc(steered.Messages, func(msg core.Message) bool { return msg.Role == core.RoleUser && core.MessageText(msg) == steering }) {
		t.Fatal("provider never saw the steering")
	}
	if !reflect.DeepEqual(before.Tools, first.Tools) || !reflect.DeepEqual(first.Tools, steered.Tools) {
		t.Error("explicit command changed the eligible tool specifications")
	}
	for _, sent := range []core.Request{first, steered} {
		conversation := sent.ProviderConversation
		if conversation == nil || swarmCommandPromptIndex(conversation.Messages) >= 0 || swarmCommandPromptIndex(conversation.TurnContext) >= 0 {
			t.Fatal("instruction leaked into native durable identity or repeating context")
		}
	}
	// Use the same delta projection native-session providers use when their
	// previous input has already been accepted.
	saved, trailing := core.SentMessages(before.Messages)
	requireAnchoredSwarmCommand(t, core.Unsent(first.Messages, saved, trailing), invocation)
	saved, trailing = core.SentMessages(first.Messages)
	nativeFollowUp := core.WithTurnContext(core.Unsent(steered.Messages, saved, trailing), steered.ProviderConversation.TurnContext)
	if swarmCommandPromptIndex(nativeFollowUp) >= 0 {
		t.Fatal("native steering replayed the launch instruction")
	}
	if swarmCommandPromptIndex(req.Messages) >= 0 || swarmCommandPromptIndex(persisted) >= 0 {
		t.Fatal("command mutated caller history or leaked into the persistence callback")
	}
	for name, data := range records {
		if strings.Contains(string(data), swarmCommandMarker) {
			t.Errorf("launch instruction leaked into persisted session record %q", name)
		}
	}

	req.SwarmModel = ""
	req.Messages = append(req.Messages, persisted...)
	req.Messages = append(req.Messages, core.UserText("Implement the second suggestion."))
	must.NoErr(t, runSwarmCommandRequest(t, e, req))
	followUp := provider.RecordedRequests()[3]
	if swarmCommandPromptIndex(followUp.Messages) >= 0 || !reflect.DeepEqual(before.Tools, followUp.Tools) || launches.Load() != 1 {
		t.Fatal("ordinary follow-up leaked opt-in, changed the eligible specs, or relaunched the swarm")
	}

	reloaded := mockprovider.NewMockProvider("reloaded").AddTextResponse("ordinary after reload")
	rebuilt := NewEngine(reloaded, nil)
	t.Cleanup(rebuilt.CloseCodeMode)
	rebuilt.SetSessionRecords(records)
	installSwarmCommandTools(t, rebuilt, nil)
	req.Tools = rebuilt.Tools().AllSpecs()
	must.NoErr(t, runSwarmCommandRequest(t, rebuilt, req))
	if swarmCommandPromptIndex(reloaded.RecordedRequests()[0].Messages) >= 0 {
		t.Fatal("normal request after reload replayed the launch instruction")
	}
}

func TestSwarmCommandRejectsUnavailableCapabilitiesBeforeInference(t *testing.T) {
	for _, tt := range []struct {
		name string
		want string
	}{
		{"no tool calling", "tool"},
		{"no selected tools", codemode.ExecToolName},
		{"missing lifecycle tool", codemode.WaitToolName},
		{"filtered native tool", "wait_agent"},
		{"zero host capacity", "capacity"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if !codemode.Available() {
				t.Skip("code mode unavailable")
			}
			provider := mockprovider.NewMockProvider("unavailable")
			e := NewEngine(provider, nil)
			t.Cleanup(e.CloseCodeMode)
			var launches atomic.Int32
			run := func(context.Context, json.RawMessage) (core.ToolOutput, error) {
				launches.Add(1)
				return core.ToolOutput{}, nil
			}
			if tt.name == "zero host capacity" {
				run = nil
			}
			installSwarmCommandTools(t, e, run)
			req := core.Request{Messages: []core.Message{core.UserText("/swarm inspect")}, SwarmModel: "provider:model", Tools: e.Tools().AllSpecs()}
			switch tt.name {
			case "no tool calling":
				provider.WithCapabilities(core.Capabilities{})
			case "no selected tools":
				req.Tools = nil
			case "missing lifecycle tool":
				req.Tools = slices.DeleteFunc(req.Tools, func(spec core.ToolSpec) bool { return spec.Name == codemode.WaitToolName })
			case "filtered native tool":
				e.SetAllowedToolsFilter([]string{codemode.ExecToolName, codemode.WaitToolName, codemode.CancelToolName, "spawn_agent"})
			}
			err := runSwarmCommandRequest(t, e, req)
			if err == nil || !strings.Contains(err.Error(), "/swarm") || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("admission error = %v, want /swarm error mentioning %q", err, tt.want)
			}
			if calls := len(provider.RecordedRequests()); calls != 0 || launches.Load() != 0 || e.HasAnyCodeModeCells() {
				t.Fatalf("unavailable command had effects: provider calls = %d, launches = %d", calls, launches.Load())
			}
		})
	}
}

func TestSwarmCommandKeepsOriginalPairOnUncommittedRetry(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	invocation := core.UserText("/swarm inspect")
	provider := newLifecycleProvider(func(_ context.Context, n int, _ core.Request) (core.Stream, error) {
		if n == 0 {
			return &errAfterEventsStream{err: &corestream.StreamIncompleteError{Transport: "test"}}, nil
		}
		return &sliceStream{events: []core.Event{{Type: core.EventTextDelta, Text: "recovered"}, {Type: core.EventDone}}}, nil
	})
	e := NewEngine(provider, nil)
	t.Cleanup(e.CloseCodeMode)
	installSwarmCommandTools(t, e, func(context.Context, json.RawMessage) (core.ToolOutput, error) {
		t.Error("command unexpectedly launched a worker during retry")
		return core.ToolOutput{}, nil
	})
	must.NoErr(t, runSwarmCommandRequest(t, e, core.Request{Messages: []core.Message{invocation}, SwarmModel: "provider:model", Tools: e.Tools().AllSpecs()}))
	if provider.callCount() != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.callCount())
	}
	first := requireAnchoredSwarmCommand(t, provider.calls[0].Messages, invocation)
	if retry := requireAnchoredSwarmCommand(t, provider.calls[1].Messages, invocation); retry != first {
		t.Error("retry changed the launch instruction")
	}
}

func TestSwarmCommandDoesNotReadmitOnRestrictedFinalTurn(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	provider := mockprovider.NewMockProvider("limited").
		AddToolCall("check", "wait_agent", map[string]string{}).
		AddTextResponse("final response without tools")
	e := NewEngine(provider, nil)
	t.Cleanup(e.CloseCodeMode)
	installSwarmCommandTools(t, e, func(context.Context, json.RawMessage) (core.ToolOutput, error) {
		t.Error("command unexpectedly launched a worker")
		return core.ToolOutput{}, nil
	})
	invocation := core.UserText("/swarm inspect")
	must.NoErr(t, runSwarmCommandRequest(t, e, core.Request{
		Messages: []core.Message{invocation}, SwarmModel: "provider:model", Tools: e.Tools().AllSpecs(),
		MaxTurns: 2, LastTurnToolChoice: &core.ToolChoice{Mode: core.ToolChoiceNone},
	}))
	requests := provider.RecordedRequests()
	if len(requests) != 2 || requests[1].ToolChoice.Mode != core.ToolChoiceNone {
		t.Fatalf("provider did not reach its tool-disabled final turn: %d requests", len(requests))
	}
	requireAnchoredSwarmCommand(t, requests[1].Messages, invocation)
	for _, tool := range requests[1].Tools {
		if strings.Contains(tool.Description, "prefer swarm.run()") {
			t.Errorf("restricted final turn still advertised swarm execution via %s", tool.Name)
		}
	}
}

func TestSwarmCommandCompactionBeforeLaunch(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	for _, disableSuffix := range []bool{false, true} {
		t.Run(fmt.Sprintf("disableSuffix=%v", disableSuffix), func(t *testing.T) {
			provider := mockprovider.NewMockProvider("compact").AddTextResponse("earlier history").AddTextResponse("done")
			e := NewEngine(provider, nil)
			t.Cleanup(e.CloseCodeMode)
			installSwarmCommandTools(t, e, func(context.Context, json.RawMessage) (core.ToolOutput, error) {
				t.Error("unexpected worker launch")
				return core.ToolOutput{}, nil
			})
			config := DefaultCompactionConfig()
			if disableSuffix {
				config.RecentRawTokenBudget = -1
			}
			e.SetCompaction(1000, config)
			invocation := core.UserText("/swarm check the current change")
			req := core.Request{Model: "current", SwarmModel: "team:current", Tools: e.Tools().AllSpecs(),
				Messages: []core.Message{core.UserText(strings.Repeat("x", 3600)), core.AssistantText("ok"), invocation}}
			err := runSwarmCommandRequest(t, e, req)
			calls := provider.RecordedRequests()
			if disableSuffix {
				if err == nil || !strings.Contains(err.Error(), "resend") || len(calls) != 1 {
					t.Fatalf("must not launch on a summary instead of the invocation: err=%v, calls=%d", err, len(calls))
				}
				return
			}
			must.NoErr(t, err)
			if len(calls) != 2 {
				t.Fatalf("want summary then coordinator, got %d requests", len(calls))
			}
			if !calls[0].Ephemeral || len(calls[0].Tools) != 0 || calls[0].SwarmModel != "" || swarmCommandPromptIndex(calls[0].Messages) >= 0 {
				t.Error("summary helper inherited the command or its tools")
			}
			requireAnchoredSwarmCommand(t, calls[1].Messages, invocation)
		})
	}
}

func TestSwarmCommandReactiveOverflowKeepsLaunch(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	provider := mockprovider.NewMockProvider("overflow").AddError(fmt.Errorf("context_length_exceeded: input exceeds the context window")).AddTextResponse("summary").AddTextResponse("done")
	e := NewEngine(provider, nil)
	t.Cleanup(e.CloseCodeMode)
	installSwarmCommandTools(t, e, func(context.Context, json.RawMessage) (core.ToolOutput, error) {
		t.Error("unexpected worker launch")
		return core.ToolOutput{}, nil
	})
	config := DefaultCompactionConfig()
	config.RecentRawTurns = 1
	e.SetCompaction(10000, config)
	invocation := core.UserText("/swarm investigate")
	req := core.Request{Model: "current", SwarmModel: "team:current", Tools: e.Tools().AllSpecs(),
		Messages: []core.Message{core.UserText("first"), core.AssistantText("one"), core.UserText("second"), core.AssistantText("two"), invocation}}
	must.NoErr(t, runSwarmCommandRequest(t, e, req))
	calls := provider.RecordedRequests()
	if len(calls) != 3 || swarmCommandPromptIndex(calls[1].Messages) >= 0 {
		t.Fatalf("want first attempt, clean summary and retry, got %d calls", len(calls))
	}
	first := requireAnchoredSwarmCommand(t, calls[0].Messages, invocation)
	if requireAnchoredSwarmCommand(t, calls[2].Messages, invocation) != first {
		t.Fatal("reactive retry changed the launch instruction")
	}
}

func TestSwarmCommandSkipsProviderFilteredHistory(t *testing.T) {
	if !codemode.Available() {
		t.Skip("code mode unavailable")
	}
	provider := mockprovider.NewMockProvider("filtered").AddTextResponse("done")
	e := NewEngine(provider, nil)
	t.Cleanup(e.CloseCodeMode)
	installSwarmCommandTools(t, e, func(context.Context, json.RawMessage) (core.ToolOutput, error) {
		t.Error("unexpected worker launch")
		return core.ToolOutput{}, nil
	})
	invocation := core.UserText("/swarm inspect")
	hidden := core.Message{Role: core.RoleUser, Parts: []core.Part{{Type: core.PartDisplayText, Text: "display only"}}}
	req := core.Request{SwarmModel: "team:current", Tools: e.Tools().AllSpecs(),
		Messages: []core.Message{core.UserText("earlier"), hidden, core.AssistantText("ok"), invocation, core.GoalSteeringText("goal")}}
	must.NoErr(t, runSwarmCommandRequest(t, e, req))
	requireAnchoredSwarmCommand(t, provider.RecordedRequests()[0].Messages, invocation)
}

func TestSwarmCommandRejectsLaunchCheckpoint(t *testing.T) {
	e := NewEngine(mockprovider.NewMockProvider("restart"), nil)
	defer e.CloseCodeMode()
	err := e.suspend(t.Context(), core.Request{SwarmModel: "team:current"}, 0, nil, true, 0)
	if err == nil || !strings.Contains(err.Error(), "/swarm") {
		t.Fatalf("reload must not silently resume as a normal turn: %v", err)
	}
}
