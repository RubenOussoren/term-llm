package chat

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/term-llm/term-llm/internal/commitworkflow"
	"github.com/term-llm/term-llm/internal/gitcommit"
	"github.com/term-llm/term-llm/internal/terminaltext"
	"github.com/term-llm/term-llm/internal/ui"
)

type CommitPhase string

const (
	CommitLoading    CommitPhase = "loading"
	CommitChoosing   CommitPhase = "choosing_scope"
	CommitPlanning   CommitPhase = "planning_scope"
	CommitReviewing  CommitPhase = "reviewing_scope"
	CommitStaging    CommitPhase = "staging"
	CommitDrafting   CommitPhase = "drafting_message"
	CommitEditing    CommitPhase = "editing"
	CommitCommitting CommitPhase = "committing"
	CommitError      CommitPhase = "error"
)

type CommitState struct {
	Phase             CommitPhase
	Intent            string
	OriginalComposer  string
	Repo              *gitcommit.Repository
	Status            gitcommit.RepositoryState
	Proposal          commitworkflow.ScopeProposal
	Selected          map[string]bool
	Cursor            int
	Message           textarea.Model
	Generated         string
	Dirty             bool
	ConfirmRegenerate bool
	ConfirmOverwrite  bool
	NeedsReview       bool
	Error             string
	Agent             string
	AgentSource       string
	ScopeSummary      string
	RetryAfterFailure bool
	RetryError        string
	cancel            context.CancelFunc
}
type commitInspectMsg struct {
	repo  *gitcommit.Repository
	state gitcommit.RepositoryState
	err   error
}
type commitStageMsg struct {
	state gitcommit.RepositoryState
	err   error
}
type commitScopeMsg struct {
	proposal commitworkflow.ScopeProposal
	meta     commitworkflow.ChildRunMetadata
	err      error
}
type commitDraftMsg struct {
	message string
	meta    commitworkflow.ChildRunMetadata
	err     error
}
type commitDoneMsg struct {
	result gitcommit.CommitResult
	err    error
}

func (m *Model) SetCommitMutationCoordinator(coordinator gitcommit.MutationCoordinator) {
	m.commitMutationCoordinator = coordinator
}
func (m *Model) cmdCommit(intent string) (tea.Model, tea.Cmd) {
	if m.commit != nil || m.streaming || m.activeSkillRunCount() > 0 || m.directShellRun != nil || m.worktreeOperationBusy() {
		return m, m.footerErrorCmd("Cannot start /commit while the checkout is busy.")
	}
	if m.sess == nil {
		return m, m.footerErrorCmd("Start or resume a session before using /commit.")
	}
	dir := m.effectiveWorkingDir()
	if strings.TrimSpace(dir) == "" {
		return m, m.footerErrorCmd("The active session has no working directory.")
	}
	editor := textarea.New()
	editor.Placeholder = "Commit subject\n\nOptional body"
	editor.Prompt = ""
	editor.SetVirtualCursor(true)
	editorStyles := editor.Styles()
	editorStyles.Focused.Base = lipgloss.NewStyle()
	editorStyles.Focused.CursorLine = lipgloss.NewStyle()
	editorStyles.Focused.Placeholder = lipgloss.NewStyle().Foreground(m.styles.Theme().Muted)
	editorStyles.Blurred = editorStyles.Focused
	editor.SetStyles(editorStyles)
	editor.SetHeight(8)
	editor.ShowLineNumbers = false
	editor.SetWidth(m.commitBodyWidth())
	original := "/commit"
	if strings.TrimSpace(intent) != "" {
		original += " " + intent
	}
	m.commit = &CommitState{Phase: CommitLoading, Intent: intent, OriginalComposer: original, Message: editor}
	m.setTextareaValue("")
	ctx := m.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	coordinator := m.commitMutationCoordinator
	return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
		repo, err := gitcommit.OpenWithCoordinator(ctx, dir, coordinator)
		if err != nil {
			return commitInspectMsg{err: err}
		}
		state, err := repo.Inspect(ctx)
		return commitInspectMsg{repo: repo, state: state, err: err}
	})
}
func (m *Model) footerErrorCmd(text string) tea.Cmd { _, cmd := m.showFooterError(text); return cmd }

func (m *Model) updateCommit(msg tea.Msg) (tea.Model, tea.Cmd) {
	state := m.commit
	if state == nil {
		return m, nil
	}
	switch value := msg.(type) {
	case commitInspectMsg:
		if value.err != nil {
			if state.RetryAfterFailure || (state.NeedsReview && strings.TrimSpace(state.Message.Value()) != "") {
				state.RetryAfterFailure = false
				state.Phase = CommitError
				state.Error = "Could not refresh repository status: " + value.err.Error() + ". The commit message remains preserved."
				return m, nil
			}
			m.setTextareaValue(state.OriginalComposer)
			m.commit = nil
			return m, m.footerErrorCmd(value.err.Error())
		}
		state.Repo = value.repo
		reviewed := state.Status.Fingerprint
		state.Status = value.state
		if state.RetryAfterFailure {
			state.RetryAfterFailure = false
			if gitcommit.FingerprintsEqual(reviewed, value.state.Fingerprint) && len(value.state.Staged) > 0 {
				state.Phase = CommitEditing
				state.NeedsReview = false
				state.Error = state.RetryError + " The staged state is unchanged; the message was preserved for retry."
				state.RetryError = ""
				return m, state.Message.Focus()
			}
			state.NeedsReview = true
			state.RetryError = ""
		}
		if state.NeedsReview {
			state.Phase = CommitReviewing
			state.Cursor = 0
			state.Selected = map[string]bool{}
			for _, change := range value.state.Staged {
				state.Selected[change.Path] = true
			}
			state.Error = "Repository state refreshed. Review the files before replacing the preserved message."
			return m, nil
		}
		if len(value.state.Staged) > 0 {
			if value.state.TotalUnstaged == 0 && value.state.TotalUntracked == 0 {
				// Everything and staged-only are identical. An explicit scope
				// request still needs planning, but not a redundant staging choice.
				if strings.TrimSpace(state.Intent) != "" {
					return m, m.startCommitScopePlan()
				}
				return m, m.startCommitDraft()
			}
			state.Phase = CommitChoosing
			return m, nil
		}
		if strings.TrimSpace(state.Intent) != "" {
			return m, m.startCommitScopePlan()
		}
		return m, m.startCommitStage(gitcommit.StageAll, nil)
	case commitStageMsg:
		if value.err != nil {
			state.Status = value.state
			state.Phase = CommitError
			state.NeedsReview = true
			state.Error = value.err.Error() + " Refresh and review repository status before continuing."
			return m, nil
		}
		state.Status = value.state
		return m, m.startCommitDraft()
	case commitScopeMsg:
		state.cancel = nil
		state.Agent = value.meta.AgentName
		state.AgentSource = value.meta.AgentSource
		if value.err != nil {
			state.Phase = CommitReviewing
			state.Error = "Scope planning failed: " + value.err.Error()
			state.Selected = map[string]bool{}
			return m, nil
		}
		state.Proposal = value.proposal
		state.ScopeSummary = value.proposal.Summary
		if value.proposal.Mode == commitworkflow.ScopeAll {
			return m, m.startCommitStage(gitcommit.StageAll, nil)
		}
		state.Selected = map[string]bool{}
		if value.proposal.Mode == commitworkflow.ScopeSelected {
			for _, path := range value.proposal.IncludePaths {
				state.Selected[path] = true
			}
		}
		state.Phase = CommitReviewing
		state.Cursor = 0
		if value.proposal.Mode == commitworkflow.ScopeNeedsManual {
			state.Error = "The request cannot be represented safely at whole-file granularity. Choose files manually, commit everything, retry, or cancel."
		}
		return m, nil
	case commitDraftMsg:
		state.cancel = nil
		state.Agent = value.meta.AgentName
		state.AgentSource = value.meta.AgentSource
		state.Phase = CommitEditing
		if value.err != nil {
			state.Error = "Message generation failed; write a message manually: " + value.err.Error()
			return m, state.Message.Focus()
		}
		state.Generated = value.message
		state.Message.SetValue(value.message)
		state.Message.MoveToBegin()
		state.Dirty = false
		state.NeedsReview = false
		state.ConfirmOverwrite = false
		state.Error = ""
		return m, state.Message.Focus()
	case commitDoneMsg:
		if value.err != nil {
			state.Phase = CommitError
			state.NeedsReview = true
			state.RetryError = value.err.Error()
			if gitcommit.IsKind(value.err, gitcommit.ErrUncertain) {
				state.Error = value.err.Error() + " The outcome is uncertain; do not retry blindly. Refresh and inspect the repository."
				return m, nil
			}
			if gitcommit.IsKind(value.err, gitcommit.ErrStale) {
				state.RetryError = ""
				state.Error = value.err.Error() + " Refresh and review the repository before retrying."
				return m, nil
			}
			state.RetryAfterFailure = true
			state.Error = value.err.Error() + " Refreshing repository status before retrying with the preserved message."
			return m, m.startCommitInspect()
		}
		m.commit = nil
		text := fmt.Sprintf("Committed %s %s", value.result.ShortOID, value.result.Subject)
		if value.result.TreeChanged {
			return m, m.footerWarningCmd(text + " — warning: a hook changed the committed tree after review.")
		}
		return m, m.footerSuccessCmd(text)
	case tea.PasteMsg:
		if state.Phase == CommitEditing {
			var cmd tea.Cmd
			state.Message, cmd = state.Message.Update(value)
			state.Dirty = state.Message.Value() != state.Generated
			return m, cmd
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.handleCommitKey(value)
	}
	return m, nil
}
func (m *Model) footerSuccessCmd(text string) tea.Cmd {
	_, cmd := m.showFooterSuccess(text)
	return cmd
}
func (m *Model) footerWarningCmd(text string) tea.Cmd {
	_, cmd := m.showFooterWarning(text)
	return cmd
}

func (m *Model) handleCommitKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.commit
	if s == nil {
		return m, nil
	}
	key := msg.String()
	if key == "esc" {
		return m, m.cancelCommit()
	}
	switch s.Phase {
	case CommitChoosing:
		switch key {
		case "e", "E":
			if m.confirmCommitMessageOverwrite("E") {
				return m, m.startCommitStage(gitcommit.StageAll, nil)
			}
		case "s", "S":
			if m.confirmCommitMessageOverwrite("S") {
				return m, m.startCommitDraft()
			}
		case "f", "F":
			if strings.TrimSpace(s.Intent) != "" && m.confirmCommitMessageOverwrite("F") {
				return m, m.startCommitScopePlan()
			}
		}
	case CommitReviewing:
		return m, m.handleCommitReviewKey(key)
	case CommitEditing:
		switch key {
		case "ctrl+s":
			return m, m.startCommitCommit()
		case "ctrl+r":
			if s.Dirty && !s.ConfirmRegenerate {
				s.ConfirmRegenerate = true
				s.Error = "Press Ctrl+R again to replace your edited message."
				return m, nil
			}
			s.ConfirmRegenerate = false
			return m, m.startCommitDraft()
		case "ctrl+f":
			s.Phase = CommitReviewing
			s.Cursor = 0
			s.NeedsReview = strings.TrimSpace(s.Message.Value()) != ""
			s.ConfirmOverwrite = false
			s.Selected = map[string]bool{}
			for _, change := range s.Status.Staged {
				s.Selected[change.Path] = true
			}
			return m, nil
		}
		var cmd tea.Cmd
		s.Message, cmd = s.Message.Update(msg)
		s.Dirty = s.Message.Value() != s.Generated
		return m, cmd
	case CommitError:
		switch key {
		case "r", "R":
			return m, m.startCommitInspect()
		case "m", "M":
			if !s.NeedsReview {
				s.Phase = CommitEditing
				return m, s.Message.Focus()
			}
		}
	}
	return m, nil
}

func (m *Model) cancelCommit() tea.Cmd {
	s := m.commit
	switch s.Phase {
	case CommitCommitting:
		s.Error = "Git commit is already running and must reach a known result."
		return nil
	case CommitStaging:
		s.Error = "Git staging is already running and must reach a known result."
		return nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
		s.Error = "Cancelling agent run…"
		return nil
	}
	m.commit = nil
	switch s.Phase {
	case CommitLoading, CommitChoosing, CommitPlanning:
		return nil
	default:
		return m.footerErrorCmd("Commit cancelled. Any confirmed staging changes remain in the index.")
	}
}

func (m *Model) handleCommitReviewKey(key string) tea.Cmd {
	s := m.commit
	paths := m.commitSelectablePaths()
	last := max(0, len(paths)-1)
	s.Cursor = min(max(0, s.Cursor), last)
	switch key {
	case "up", "k":
		s.Cursor = max(0, s.Cursor-1)
	case "down", "j":
		s.Cursor = min(last, s.Cursor+1)
	case " ":
		if len(paths) > 0 {
			path := paths[s.Cursor]
			s.Selected[path] = !s.Selected[path]
		}
	case "enter":
		if !m.confirmCommitMessageOverwrite("Enter") {
			return nil
		}
		var selected []string
		for _, p := range paths {
			if s.Selected[p] {
				selected = append(selected, p)
			}
		}
		return m.startCommitStage(gitcommit.StageExactSelection, selected)
	case "a", "A":
		if m.confirmCommitMessageOverwrite("A") {
			return m.startCommitStage(gitcommit.StageAll, nil)
		}
	case "r", "R":
		if m.confirmCommitMessageOverwrite("R") {
			return m.startCommitScopePlan()
		}
	}
	return nil
}

func (m *Model) confirmCommitMessageOverwrite(action string) bool {
	s := m.commit
	if s == nil || !s.NeedsReview || strings.TrimSpace(s.Message.Value()) == "" {
		return true
	}
	if !s.ConfirmOverwrite {
		s.ConfirmOverwrite = true
		s.Error = fmt.Sprintf("This will regenerate and replace the preserved message. Press %s again to continue.", action)
		return false
	}
	s.ConfirmOverwrite = false
	s.NeedsReview = false
	return true
}

func (m *Model) startCommitInspect() tea.Cmd {
	s := m.commit
	s.Phase = CommitLoading
	s.Error = ""
	ctx := m.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		state, err := s.Repo.Inspect(ctx)
		return commitInspectMsg{repo: s.Repo, state: state, err: err}
	})
}
func (m *Model) startCommitStage(mode gitcommit.StageMode, paths []string) tea.Cmd {
	s := m.commit
	s.Phase = CommitStaging
	s.Error = ""
	ctx := m.rootCtx
	if ctx == nil {
		ctx = context.Background()
	}
	request := gitcommit.StageRequest{Mode: mode, Paths: paths, StatusToken: s.Status.StatusToken}
	expected := s.Status.Fingerprint
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		next, err := s.Repo.Stage(ctx, request, expected)
		return commitStageMsg{state: next, err: err}
	})
}
func (m *Model) startCommitScopePlan() tea.Cmd {
	s := m.commit
	if m.childRunner == nil {
		s.Phase = CommitReviewing
		s.Error = "Commit scope agent is unavailable. Select whole files manually or commit everything."
		s.Selected = map[string]bool{}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.Phase = CommitPlanning
	s.Error = ""
	request := commitworkflow.Request{ParentSessionID: m.SessionID(), CheckoutDir: s.Repo.CheckoutRoot(), AgentName: m.commitAgentName(), Intent: s.Intent, ExpectedFingerprint: s.Status.Fingerprint, ExpectedStatusToken: s.Status.StatusToken, Runner: m.childRunner}
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		proposal, meta, err := commitworkflow.New().PlanScope(ctx, request)
		return commitScopeMsg{proposal: proposal, meta: meta, err: err}
	})
}
func (m *Model) startCommitDraft() tea.Cmd {
	s := m.commit
	s.Phase = CommitDrafting
	s.Error = ""
	if m.childRunner == nil {
		s.Phase = CommitEditing
		s.Error = "Commit message agent is unavailable; write a message manually."
		return s.Message.Focus()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	request := commitworkflow.Request{ParentSessionID: m.SessionID(), CheckoutDir: s.Repo.CheckoutRoot(), AgentName: m.commitAgentName(), Intent: s.Intent, ScopeSummary: s.ScopeSummary, ExpectedFingerprint: s.Status.Fingerprint, Runner: m.childRunner}
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		message, meta, err := commitworkflow.New().DraftMessage(ctx, request)
		return commitDraftMsg{message: message, meta: meta, err: err}
	})
}
func (m *Model) startCommitCommit() tea.Cmd {
	s := m.commit
	message := s.Message.Value()
	if strings.TrimSpace(message) == "" || strings.TrimSpace(strings.SplitN(message, "\n", 2)[0]) == "" {
		s.Error = "A non-empty subject is required."
		return nil
	}
	s.Phase = CommitCommitting
	s.Error = ""
	expected := s.Status.Fingerprint
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		result, err := s.Repo.Commit(context.Background(), message, expected)
		return commitDoneMsg{result: result, err: err}
	})
}
func (m *Model) commitAgentName() string {
	if m.config == nil {
		return "commit-message"
	}
	return m.config.Commit.EffectiveMessageAgent()
}
func (m *Model) commitSelectablePaths() []string {
	if m.commit == nil {
		return nil
	}
	seen := map[string]struct{}{}
	var paths []string
	for _, list := range [][]gitcommit.Change{m.commit.Status.Staged, m.commit.Status.Unstaged, m.commit.Status.Untracked} {
		for _, change := range list {
			if _, ok := seen[change.Path]; !ok {
				seen[change.Path] = struct{}{}
				paths = append(paths, change.Path)
			}
		}
	}
	sort.Strings(paths)
	return paths
}

// commitBodyWidth leaves room for the border, padding, and terminal margins.
// An 80-cell editor accommodates conventional 72–76-column hard-wrapped bodies
// plus the textarea cursor cell, avoiding a second wrap of their final words.
func (m *Model) commitBodyWidth() int {
	if m.width <= 0 {
		return 80
	}
	if m.width < 12 {
		return max(1, m.width-2)
	}
	return min(80, m.width-10)
}

func (m *Model) renderCommit() string {
	s := m.commit
	if s == nil {
		return ""
	}
	width := m.commitBodyWidth()
	theme := m.styles.Theme()
	accent := lipgloss.NewStyle().Bold(true).Foreground(theme.Primary)
	muted := lipgloss.NewStyle().Foreground(theme.Muted)
	warning := lipgloss.NewStyle().Foreground(theme.Warning)
	height := m.height
	if height <= 0 {
		height = 32
	}
	paddingY, paddingX := 1, 2
	if height < 16 {
		paddingY = 0
	}
	if m.width > 0 && m.width < 12 {
		paddingX = 0
	}
	bodyHeight := max(1, height-2-2*paddingY)
	border := lipgloss.RoundedBorder()
	if (m.width > 0 && m.width < 3) || height < 3 {
		border = lipgloss.Border{}
		paddingY, paddingX = 0, 0
		width = max(1, m.width)
		bodyHeight = height
	}
	line := func(text string) string { return ansi.Truncate(terminaltext.SanitizeSingleLine(text), width, "…") }
	rows := []string{accent.Render("Git commit")}
	branch := s.Status.Branch
	if s.Status.Detached {
		branch = "detached HEAD"
	}
	if branch != "" {
		rows = append(rows, line(branch))
	}
	rows = append(rows, muted.Render(line(fmt.Sprintf("%d staged · %d unstaged · %d untracked", s.Status.TotalStaged, s.Status.TotalUnstaged, s.Status.TotalUntracked))))
	hasIntent := strings.TrimSpace(s.Intent) != ""
	if hasIntent {
		rows = append(rows, muted.Render(line("Request: "+s.Intent)))
	}
	rows = append(rows, "")

	body, help, minimumBody := m.commitPhaseContent(accent, muted, hasIntent)
	helpLines := wrapCommitHelp(help, width)
	// Reserve the phase's minimum body, all help, and a separator before fitting metadata.
	metadataRoom := bodyHeight - minimumBody - len(helpLines) - 1
	rows, notices := s.fitCommitMetadata(rows, metadataRoom, width, line, muted, warning)
	available := max(1, bodyHeight-len(rows)-len(notices)-len(helpLines)-1)
	switch s.Phase {
	case CommitEditing:
		s.Message.SetWidth(width)
		s.Message.SetHeight(max(1, min(8, available-1)))
		body = append([]string{muted.Render("Commit message")}, strings.Split(s.Message.View(), "\n")...)
	case CommitReviewing:
		body = m.renderCommitReview(available, line, muted, accent)
	}
	rows = append(rows, body...)
	rows = append(rows, notices...)
	// Reserve the footer even on short terminals, keeping its final cancellation/wait hint.
	if len(helpLines) > bodyHeight {
		helpLines[bodyHeight-1] = helpLines[len(helpLines)-1]
		helpLines = helpLines[:bodyHeight]
	}
	room := bodyHeight - len(helpLines)
	rows = rows[:min(len(rows), room)]
	if len(rows) < room {
		rows = append(rows, "")
	}
	for _, hint := range helpLines {
		rows = append(rows, muted.Render(hint))
	}
	// Truncate every row before Lip Gloss can soft-wrap it beyond the height budget.
	for i := range rows {
		rows[i] = ansi.Truncate(rows[i], width, "…")
	}
	frameWidth := width + 2*paddingX
	if border.Top != "" {
		frameWidth += 2
	}
	return lipgloss.NewStyle().Border(border).BorderForeground(theme.Border).
		Padding(paddingY, paddingX).Width(frameWidth).Render(strings.Join(rows, "\n"))
}

// Editing and review render their bodies after layout; the other phases use fixed rows.
func (m *Model) commitPhaseContent(accent, muted lipgloss.Style, hasIntent bool) (body []string, help string, minimumBody int) {
	s := m.commit
	help = "esc cancel"
	switch s.Phase {
	case CommitLoading:
		body = []string{m.spinner.View() + " Inspecting checkout…"}
	case CommitPlanning:
		body = []string{m.spinner.View() + " Planning which files to include…"}
	case CommitStaging:
		body = []string{m.spinner.View() + " Staging selected changes…"}
		help = "Please wait · staging cannot be cancelled"
	case CommitDrafting:
		body = []string{m.spinner.View() + " Drafting commit message…"}
	case CommitCommitting:
		body = []string{m.spinner.View() + " Committing changes…", muted.Render("Running Git hooks and signing")}
		help = "Please wait · commit cannot be cancelled"
	case CommitChoosing:
		body = []string{"You already have staged changes.", "", accent.Render("e") + "  Commit everything", accent.Render("s") + "  Commit staged changes only"}
		if hasIntent {
			body = append(body, accent.Render("f")+"  Follow request and review files")
		}
	case CommitReviewing:
		return nil, "↑/↓ move · space toggle · enter apply\na all files · r retry · esc cancel", 3
	case CommitEditing:
		return nil, "ctrl+s commit · ctrl+r regenerate\nctrl+f review files · esc cancel", 2
	case CommitError:
		if s.NeedsReview {
			return []string{"Refresh the checkout before continuing."}, "r refresh · esc cancel", 1
		}
		return []string{"Refresh the checkout or write a message manually."}, "r refresh · m write message · esc cancel", 1
	}
	return body, help, len(body)
}

// wrapCommitHelp wraps between shortcuts, never between a key and its action.
func wrapCommitHelp(help string, width int) []string {
	var lines []string
	for _, group := range strings.Split(help, "\n") {
		current := ""
		for _, hint := range strings.Split(group, " · ") {
			if current == "" {
				current = hint
				continue
			}
			next := current + " · " + hint
			if lipgloss.Width(next) > width {
				lines = append(lines, ansi.Truncate(current, width, "…"))
				current = hint
			} else {
				current = next
			}
		}
		lines = append(lines, ansi.Truncate(current, width, "…"))
	}
	return lines
}

func (s *CommitState) fitCommitMetadata(rows []string, room, width int, line func(string) string, muted, warning lipgloss.Style) ([]string, []string) {
	var notices []string
	if s.Phase == CommitReviewing && s.Proposal.Summary != "" {
		notices = append(notices, muted.Render(line(s.Proposal.Summary)))
	}
	if s.Agent != "" {
		notices = append(notices, muted.Render(line("Agent: "+s.Agent+commitAgentSourceLabel(s.AgentSource))))
	}
	optional := len(notices)
	if s.Error != "" {
		// Keep confirmations readable without letting hook/agent errors grow the panel.
		errorLines := strings.Split(ansi.Wrap(terminaltext.SanitizeSingleLine(s.Error), width, ""), "\n")
		if len(errorLines) > 3 {
			errorLines = append(errorLines[:2], ansi.Truncate(errorLines[2], max(1, width-1), "")+"…")
		}
		for _, text := range errorLines {
			notices = append(notices, warning.Render(text))
		}
	}
	// Keep the title, then drop optional notices from the front and error rows from the back.
	excess := max(0, len(rows)+len(notices)-room)
	dropHeader := min(excess, len(rows)-1)
	dropOptional := min(excess-dropHeader, optional)
	dropErrors := excess - dropHeader - dropOptional
	rows = rows[:len(rows)-dropHeader]
	notices = notices[dropOptional:max(dropOptional, len(notices)-dropErrors)]
	if dropErrors > 0 && len(notices) > 0 {
		last := len(notices) - 1
		notices[last] = warning.Render(ansi.Truncate(ansi.Strip(notices[last]), max(0, width-1), "") + "…")
	}
	return rows, notices
}

func (m *Model) renderCommitReview(available int, line func(string) string, muted, accent lipgloss.Style) []string {
	s := m.commit
	paths := m.commitSelectablePaths()
	body := []string{muted.Render(line(fmt.Sprintf("Files to include · %d selected", countSelectedCommitPaths(paths, s.Selected))))}
	if len(paths) == 0 {
		return append(body, muted.Render("No changed files"))
	}
	start, end := ui.VisibleRange(len(paths), s.Cursor, max(1, available-2))
	for i := start; i < end; i++ {
		mark := "○"
		if s.Selected[paths[i]] {
			mark = "●"
		}
		row := mark + " " + paths[i]
		if i == s.Cursor {
			body = append(body, accent.Render(line("❯ "+row)))
		} else {
			body = append(body, line("  "+row))
		}
	}
	return append(body, muted.Render(line(fmt.Sprintf("%d–%d of %d files", start+1, end, len(paths)))))
}

func countSelectedCommitPaths(paths []string, selected map[string]bool) int {
	count := 0
	for _, path := range paths {
		if selected[path] {
			count++
		}
	}
	return count
}

func commitAgentSourceLabel(source string) string {
	if source == "" {
		return ""
	}
	return " (" + source + ")"
}

func (m *Model) commitBusy() bool {
	if m.commit == nil {
		return false
	}
	switch m.commit.Phase {
	case CommitLoading, CommitPlanning, CommitStaging, CommitDrafting, CommitCommitting:
		return true
	default:
		return false
	}
}
