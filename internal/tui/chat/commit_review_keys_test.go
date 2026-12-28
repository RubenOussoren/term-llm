package chat

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/term-llm/term-llm/internal/gitcommit"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestCommitReviewConfirmsBeforeStagingSelection(t *testing.T) {
	m, dir := commitTUIModel(t)
	for _, name := range []string{"selected.txt", "other.txt"} {
		must.NoErr(t, os.WriteFile(filepath.Join(dir, name), []byte("new\n"), 0644))
	}
	repo, err := gitcommit.Open(context.Background(), dir)
	must.NoErr(t, err)
	status, err := repo.Inspect(context.Background())
	must.NoErr(t, err)
	editor := textarea.New()
	editor.SetValue("Preserved draft")
	m.commit = &CommitState{
		Phase: CommitReviewing, Repo: repo, Status: status, Message: editor,
		NeedsReview: true, Selected: map[string]bool{"selected.txt": true},
	}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	if _, cmd := m.Update(enter); cmd != nil || m.commit.Phase != CommitReviewing ||
		m.commit.Message.Value() != "Preserved draft" || !strings.Contains(m.commit.Error, "Press Enter again") {
		t.Fatal("applying a new selection did not protect the preserved draft")
	}
	_, cmd := m.Update(enter)
	if cmd == nil || m.commit.Phase != CommitStaging {
		t.Fatal("confirming the selection did not start staging")
	}
	applyCommitCmd(t, m, cmd)
	if got := commitTUICaptureGit(t, dir, "diff", "--cached", "--name-only"); got != "selected.txt" {
		t.Fatalf("staged files = %q, want exactly selected.txt", got)
	}
}
