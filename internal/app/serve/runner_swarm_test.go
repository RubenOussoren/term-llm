//go:build !js

package serve

import (
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	runpkg "github.com/term-llm/term-llm/internal/run"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/sessiontest"
)

func TestRunnerSwarmOnlyOnRootChat(t *testing.T) {
	for _, req := range []runpkg.Request{
		{Platform: runpkg.PlatformJob}, {Platform: runpkg.PlatformChat, IsSubagent: true},
		{Platform: runpkg.PlatformChat, Progressive: &runpkg.ProgressiveOptions{}},
		{Platform: runpkg.PlatformChat, Continuation: &core.Continuation{}},
		{Platform: runpkg.PlatformChat, Persistent: core.NewPersistentTurn()},
	} {
		req.SwarmModel = "mock:current"
		if _, err := (&cmdRunner{}).Run(t.Context(), req, nil); err == nil || !strings.Contains(err.Error(), "/swarm") {
			t.Errorf("unexpected admission: %v", err)
		}
	}
}

func TestRunnerSwarmOnlyFirstGoalPass(t *testing.T) {
	store := sessiontest.Open(t, ":memory:")
	const id = "swarm-goal"
	createGoalTestSession(t, store, id, session.NewGoal("finish review", 10, time.Now()))
	provider := mockprovider.NewMockProvider("mock").WithCapabilities(core.Capabilities{ToolCalls: true})
	provider.AddTurn(mockprovider.MockTurn{Text: "reviewed", Usage: core.Usage{InputTokens: 15}})
	provider.AddTextResponse("wrapped up")
	runner := newCmdRunner(goalTestConfig(), cmdRunnerOptions{Store: store, Tools: "spawn_agent,spawn_script", ToolsSet: true})
	const invocation = "/swarm review changes"
	_, err := runner.Run(t.Context(), runpkg.Request{
		Platform: runpkg.PlatformChat, SessionID: id, ProviderInstance: provider, Persist: true,
		Messages: []core.Message{core.UserText(invocation)}, SwarmModel: "team:current-medium",
	}, eventSinkFunc(nil))
	must.NoErr(t, err)
	requests := provider.RecordedRequests()
	if len(requests) != 2 {
		t.Fatalf("got %d provider requests, want the initial and budget wrap-up passes", len(requests))
	}
	for i, request := range requests {
		prompt, user := -1, -1
		for j, msg := range request.Messages {
			if msg.Role == core.RoleDeveloper && strings.Contains(core.MessageText(msg), "team:current-medium") {
				prompt = j
			}
			if core.MessageText(msg) == invocation {
				user = j
			}
		}
		if i == 0 && (prompt < 0 || prompt >= user) || i == 1 && prompt >= 0 {
			t.Errorf("pass %d: swarm prompt at %d, invocation at %d", i, prompt, user)
		}
	}
}
