package chat

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestCmdHandoverStaleFileRejectsExplicitModeButFallsBackInAuto(t *testing.T) {
	worktree := t.TempDir()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	path, err := session.GetHandoverPath(worktree, "2026-01-01")
	must.NoErr(t, err, "get plan path")
	must.NoErr(t, os.MkdirAll(filepath.Dir(path), 0o755), "create plan directory")
	must.NoErr(t, os.WriteFile(path, []byte("an old session's plan"), 0o644), "write plan")

	m := newFileHandoverTestModel(path, "stale-plan")
	m.sess.WorktreeDir = worktree
	stale := m.sess.CreatedAt.Add(-time.Hour)
	must.NoErr(t, os.Chtimes(path, stale, stale), "backdate plan")

	m.altScreen = true
	m.cmdHandover([]string{"@developer"})
	if notice := m.footerMessage + m.dialog.title; !strings.Contains(notice, "predates this session") {
		t.Fatalf("explicit file mode should report the stale plan, got %q", notice)
	}

	m.currentAgent.HandoverMode = ""
	assertHandoverDocument(t, handoverCommand(t, m), "(No prior conversation to hand over.)")
}
