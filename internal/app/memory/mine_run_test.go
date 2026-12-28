package memory

import (
	"context"
	"testing"

	"github.com/term-llm/term-llm/internal/llm/core"
	"github.com/term-llm/term-llm/internal/llm/mockprovider"
	memorydb "github.com/term-llm/term-llm/internal/memory"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestMineDryRunExtractsWithoutPersistingOrRunningFollowups(t *testing.T) {
	provider := mockprovider.NewMockProvider("dry-run").AddToolCall("create", "memory_create_fragment", map[string]string{
		"path": "fragments/dry-run.md", "content": "A durable fact for this test",
	}).AddTextResponse("done")
	opts, writer := nativeMineFixture(t, provider)
	opts.DryRun, opts.Embed, opts.Insights = true, true, true
	opts.EmbedProvider, opts.Promote = "invalid-test-provider", "always"
	ctx := context.Background()
	id := "dry-run-source"
	must.NoErr(t, writer.Create(ctx, &session.Session{ID: id, Agent: opts.Agent, Status: session.StatusComplete}))
	for _, text := range []string{"First fact", "Second fact", "Third fact", "Fourth fact"} {
		must.NoErr(t, writer.AddMessage(ctx, id, session.NewMessage(id, core.UserText(text), -1)))
	}
	store, err := opts.OpenStore()
	must.NoErr(t, err)
	defer store.Close()
	must.NoErr(t, store.RecordImage(ctx, &memorydb.ImageRecord{Agent: opts.Agent, Prompt: "A safe image", OutputPath: "/synthetic/dry-run.png", Provider: "fixture"}))

	must.NoErr(t, Mine(opts))

	if n := len(provider.RecordedRequests()); n != 2 {
		t.Fatalf("got %d provider requests, want only the two extraction turns", n)
	}
	state, err := store.GetState(ctx, id)
	must.NoErr(t, err)
	if state != nil {
		t.Fatalf("dry run advanced cursor: %+v", state)
	}
	fragments, err := store.ListFragments(ctx, memorydb.ListOptions{Agent: opts.Agent})
	must.NoErr(t, err)
	if len(fragments) != 0 {
		t.Fatalf("dry run persisted %d fragment(s)", len(fragments))
	}
}
