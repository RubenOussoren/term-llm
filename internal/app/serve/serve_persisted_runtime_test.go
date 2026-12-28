package serve

import (
	"context"
	"testing"

	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
	"github.com/term-llm/term-llm/internal/testutil/sessiontest"
)

// Insert the winner between the initial (missing) read and our attempted insert.
type runtimeCreateRaceStore struct {
	session.Store
	winner *session.Session
}

func (s runtimeCreateRaceStore) Create(ctx context.Context, candidate *session.Session) error {
	if err := s.Store.Create(ctx, s.winner); err != nil {
		return err
	}
	return s.Store.Create(ctx, candidate)
}

func TestSyncPersistedSessionRuntimeReconcilesConcurrentCreate(t *testing.T) {
	ctx := t.Context()
	winner := &session.Session{
		ID: "raced-session", Name: "Concurrent writer", Provider: "openai", ProviderKey: "openai",
		Model: "gpt-5.6-terra", ReasoningMode: "pro", Agent: "developer", CWD: t.TempDir(), LastContextWindow: 128000,
	}
	store := sessiontest.New(t)
	srv := &serveServer{store: runtimeCreateRaceStore{Store: store, winner: winner}}
	rt := &serveRuntime{providerKey: "openai", defaultModel: "gpt-5.6-terra"}
	must.NoErr(t, srv.syncPersistedSessionRuntime(ctx, winner.ID, rt, "gpt-5.6-sol", "high", "standard", false, "", false))

	got, err := store.Get(ctx, winner.ID)
	must.NoErr(t, err)
	if got == nil || got.Name != winner.Name || got.Agent != winner.Agent || got.CWD != winner.CWD || got.ReasoningMode != "pro" {
		t.Fatalf("concurrent writer's metadata was not preserved: %+v", got)
	}
	if got.Model != "gpt-5.6-sol" || got.ReasoningEffort != "high" || got.LastContextWindow != 0 {
		t.Fatalf("runtime settings were not reconciled: model=%q effort=%q window=%d", got.Model, got.ReasoningEffort, got.LastContextWindow)
	}
	if rt.sessionMeta == nil || rt.sessionMeta.Model != got.Model || rt.sessionMeta.Name != got.Name {
		t.Fatalf("runtime metadata does not match the reconciled row: %+v", rt.sessionMeta)
	}
}
