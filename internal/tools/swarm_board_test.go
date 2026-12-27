package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

const swarmBoardRunnerParent = "swarm-board-runner-parent"

type swarmBoardTestRunner struct{ swarmTestRunner }

func (*swarmBoardTestRunner) ParentAgentSessionID() string { return swarmBoardRunnerParent }

func TestRunSwarmBoardHistory(t *testing.T) {
	for _, tc := range []struct {
		name, contextParent, wantParent string
		cancel                          bool
	}{
		{"context takes precedence", "swarm-board-context-parent", "swarm-board-context-parent", false},
		{"runner fallback on cancellation", "", swarmBoardRunnerParent, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := context.Background()
				if tc.contextParent != "" {
					ctx = core.ContextWithSessionID(ctx, tc.contextParent)
				}
				ctx, cancel := context.WithCancel(ctx)
				defer cancel()
				release := make(chan struct{})
				defer close(release)
				posted := make(chan error, 1)
				runner := &swarmBoardTestRunner{}
				runner.run = func(ctx context.Context, _, _ string, _ int, _ string, _ SubagentEventCallback, opts SpawnAgentRunOptions) (SpawnAgentRunResult, error) {
					_, err := invokeSwarmTestBoard(ctx, opts.Swarm.HostTools, "board_post", `{"message":"ready to review"}`)
					posted <- err
					<-release
					return SpawnAgentRunResult{Output: "done", SessionID: opts.ChildSessionID}, ctx.Err()
				}
				spawn := NewSpawnAgentTool(DefaultSpawnConfig(), 0)
				spawn.SetRunner(runner)
				bound := spawn.bindCodeMode()
				history := spawn.SwarmBoards()
				if history != bound.SwarmBoards() {
					t.Fatal("cell binding did not share board history")
				}
				done := make(chan error, 1)
				go func() {
					_, err := bound.RunSwarm(ctx, json.RawMessage(`{"label":" Review   changes ","agents":[{"agent":"developer","prompt":"work"}]}`), nil)
					done <- err
				}()

				select {
				case err := <-posted:
					must.NoErr(t, err)
				case err := <-done:
					t.Fatalf("swarm finished before posting: %v", err)
				}
				boards := history.Summaries(tc.wantParent)
				if len(boards) != 1 || boards[0].Label != "Review changes" || boards[0].Workers != 1 || boards[0].PostCount != 1 || boards[0].EndedAt != 0 {
					t.Fatalf("unexpected running board history: %+v", boards)
				}
				id := boards[0].ID
				if detail, ok := history.Detail(tc.wantParent, id); !ok || len(detail.Posts) != 1 || detail.Posts[0].From != "w01" || detail.Posts[0].Agent != "developer" || detail.Posts[0].Message != "ready to review" {
					t.Fatalf("unexpected board detail: %+v (found=%v)", detail, ok)
				}
				if tc.contextParent != "" && len(history.Summaries(swarmBoardRunnerParent)) != 0 {
					t.Fatal("context-scoped board leaked to runner fallback session")
				}

				if tc.cancel {
					cancel()
				}
				release <- struct{}{}
				if err := <-done; tc.cancel && !errors.Is(err, context.Canceled) || !tc.cancel && err != nil {
					t.Fatalf("RunSwarm error = %v, cancelled = %v", err, tc.cancel)
				}
				if detail, ok := history.Detail(tc.wantParent, id); !ok || detail.EndedAt == 0 || len(detail.Posts) != 1 {
					t.Fatalf("unexpected finished board detail: %+v (found=%v)", detail, ok)
				}
			})
		})
	}
}

func TestRunSwarmBoardHistorySkipsPreflightRejection(t *testing.T) {
	runner := &swarmTestRunner{check: func(context.Context, string, string, []string) error {
		return errors.New("agent unavailable")
	}}
	spawn := swarmTestTool(runner, 1)
	const parent = "swarm-board-rejected-parent"
	ctx := core.ContextWithSessionID(t.Context(), parent)
	if _, err := spawn.RunSwarm(ctx, json.RawMessage(oneSwarmMember), nil); err == nil {
		t.Fatal("RunSwarm accepted a preflight rejection")
	}
	if boards := spawn.SwarmBoards().Summaries(parent); len(boards) != 0 {
		t.Fatalf("board registered before preflight passed: %+v", boards)
	}
}
