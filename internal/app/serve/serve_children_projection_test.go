package serve

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestProjectSessionChildrenSortsBeforeTruncating(t *testing.T) {
	store := &boundedChildProjectionStore{}
	stamp := time.Unix(1_700_000_000, 0)
	want := make([]string, maxChildRunProjection)
	for i := range want {
		want[i] = fmt.Sprintf("child-%03d", i)
	}
	// The overflow row sorts last but would win the revision if projected:
	// at the same timestamp a terminal child carries an extra revision tick.
	store.rows = append(store.rows, session.SessionSummary{ID: "z-overflow", UpdatedAt: stamp, Status: session.StatusComplete})
	for i := len(want) - 1; i >= 0; i-- {
		store.rows = append(store.rows, session.SessionSummary{ID: want[i], UpdatedAt: stamp})
	}

	srv := &serveServer{store: store}
	got, err := srv.projectSessionChildren(t.Context(), "parent")
	must.NoErr(t, err)
	if !got.Truncated || len(got.Items) != len(want) || got.Revision != stamp.UnixMilli() {
		t.Fatalf("truncated=%t, items=%d, revision=%d; want true, %d, %d", got.Truncated, len(got.Items), got.Revision, len(want), stamp.UnixMilli())
	}
	for i, item := range got.Items {
		if item.SessionID != want[i] {
			t.Fatalf("child %d: got %q, want %q", i, item.SessionID, want[i])
		}
	}
	if !slices.Equal(store.messageReads, want) {
		t.Fatalf("message reads = %v; want only the projected children in order", store.messageReads)
	}
}

type boundedChildProjectionStore struct {
	session.NoopStore
	rows         []session.SessionSummary
	messageReads []string
}

func (s *boundedChildProjectionStore) List(_ context.Context, _ session.ListOptions) ([]session.SessionSummary, error) {
	return slices.Clone(s.rows), nil
}

func (s *boundedChildProjectionStore) GetMessages(_ context.Context, id string, _, _ int) ([]session.Message, error) {
	s.messageReads = append(s.messageReads, id)
	return nil, nil
}
