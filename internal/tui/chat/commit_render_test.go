package chat

import (
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/commitworkflow"
	"github.com/term-llm/term-llm/internal/gitcommit"
)

func TestCommitReviewPanelFitsNoticesByPriority(t *testing.T) {
	m := commitTUIModelAt(t.TempDir())
	m.width = 80
	m.commit = &CommitState{
		Phase:    CommitReviewing,
		Intent:   "Review the changes",
		Agent:    "commit-message",
		Proposal: commitworkflow.ScopeProposal{Summary: "Proposed scope"},
		Error:    strings.Repeat("hook failure description ", 30),
		Status:   gitcommit.RepositoryState{Branch: "feature-test", Untracked: []gitcommit.Change{{Path: "selected.txt"}}},
		Selected: map[string]bool{"selected.txt": true},
	}
	for _, tc := range []struct {
		height            int
		wantBranch        bool
		wantScopeAndAgent bool
		wantErrors        int
	}{
		{height: 18, wantBranch: true, wantScopeAndAgent: true, wantErrors: 3},
		{height: 12, wantErrors: 3},
		{height: 11, wantErrors: 2},
		{height: 9},
	} {
		t.Run(strconv.Itoa(tc.height), func(t *testing.T) {
			m.height = tc.height
			panel := ansi.Strip(m.renderCommit())
			for _, want := range []string{"Git commit", "❯ ● selected.txt", "enter apply", "esc cancel"} {
				if !strings.Contains(panel, want) {
					t.Fatalf("missing %q:\n%s", want, panel)
				}
			}
			if strings.Contains(panel, "feature-test") != tc.wantBranch ||
				strings.Contains(panel, "Proposed scope") != tc.wantScopeAndAgent ||
				strings.Contains(panel, "Agent: commit-message") != tc.wantScopeAndAgent {
				t.Fatalf("unexpected optional metadata:\n%s", panel)
			}
			var errorRows []string
			for _, row := range strings.Split(panel, "\n") {
				if strings.Contains(row, "hook failure") {
					errorRows = append(errorRows, row)
				}
			}
			if len(errorRows) != tc.wantErrors || (tc.wantErrors > 0 && !strings.Contains(errorRows[tc.wantErrors-1], "…")) {
				t.Fatalf("expected %d error rows with ellipsis at the end, got %q:\n%s", tc.wantErrors, errorRows, panel)
			}
		})
	}
}
