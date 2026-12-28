package session

import (
	"context"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestSQLiteStoreListIDScope(t *testing.T) {
	store := openTestStore(t, ":memory:")
	ctx := context.Background()
	first := &Session{ID: "first", Name: "wanted", Provider: "test", Model: "test-model"}
	second := &Session{ID: "second", Name: "wanted", Provider: "test", Model: "test-model"}
	for _, sess := range []*Session{first, second, {ID: "other", Provider: "test", Model: "test-model"}} {
		must.NoErr(t, store.Create(ctx, sess))
	}

	rows, err := store.List(ctx, ListOptions{
		IDs: []string{" first ", "first", " second", "other", "\t"}, Name: "wanted", Provider: "test",
		SortByNumberDesc: true, Limit: -1, Offset: 1,
	})
	must.NoErr(t, err)
	if len(rows) != 1 || rows[0].ID != first.ID {
		t.Fatalf("List with normalized IDs, name filter and offset = %v, want only %s", summaryIDs(rows), first.ID)
	}

	// Explicitly empty scopes short-circuit even if the cursor would be invalid.
	rows, err = store.List(ctx, ListOptions{IDs: []string{"", " \t"}, ProjectCursor: &ProjectSessionCursor{}})
	must.NoErr(t, err)
	if rows == nil || len(rows) != 0 {
		t.Fatalf("all-blank ID scope = %#v, want a non-nil empty page", rows)
	}
	rows, err = store.List(ctx, ListOptions{IDs: []string{"missing"}})
	must.NoErr(t, err)
	if rows != nil {
		t.Fatalf("no matching ID = %#v, want nil", rows)
	}
}

func TestSQLiteStoreListActivityFallback(t *testing.T) {
	store := openTestStore(t, ":memory:")
	ctx := context.Background()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first := &Session{ID: "user-activity", Provider: "test", Model: "test-model", CreatedAt: base}
	second := &Session{ID: "no-messages", Provider: "test", Model: "test-model", CreatedAt: base.Add(time.Minute)}
	must.NoErr(t, store.Create(ctx, first))
	must.NoErr(t, store.Create(ctx, second))
	lastUser := base.Add(2 * time.Minute)
	_, err := store.db.ExecContext(ctx, `UPDATE sessions SET last_message_at = NULL, last_user_message_at = ? WHERE id = ?`, lastUser, first.ID)
	must.NoErr(t, err)

	page, err := store.List(ctx, ListOptions{SortByActivity: true, Limit: 1})
	must.NoErr(t, err)
	if len(page) != 1 || page[0].ID != first.ID || !page[0].LastMessageAt.Equal(lastUser) {
		t.Fatalf("first page = %+v, want %s at last user activity %v", page, first.ID, lastUser)
	}
	cursor, err := DecodeProjectSessionCursor(EncodeRecentSessionCursor(page[0]))
	must.NoErr(t, err)
	page, err = store.List(ctx, ListOptions{SortByActivity: true, ProjectCursor: &cursor, Limit: 1})
	must.NoErr(t, err)
	if len(page) != 1 || page[0].ID != second.ID || !page[0].LastMessageAt.Equal(second.CreatedAt) {
		t.Fatalf("next page = %+v, want %s at creation time %v", page, second.ID, second.CreatedAt)
	}
}
