package serve

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/testutil/must"
)

func TestResolveWorkspaceDeviceWorktreeWithoutUIHeaders(t *testing.T) {
	repo, err := filepath.EvalSymlinks(newEmptyGitRepoForTest(t))
	must.NoErr(t, err)
	outside := t.TempDir()
	for _, tc := range []struct {
		name   string
		srv    *serveServer
		path   string
		want   serveWorkspaceBinding
		status int
		code   string
	}{
		{name: "legacy startup checkout", srv: &serveServer{startupDir: repo}, path: " " + repo + " ",
			want: serveWorkspaceBinding{RootDir: repo, RuntimeDir: repo, RepoRoot: repo}},
		{name: "legacy unmanaged path", srv: &serveServer{startupDir: repo}, path: outside,
			status: http.StatusBadRequest, code: "invalid_worktree"},
		{name: "legacy non-Git startup", srv: &serveServer{startupDir: outside}, path: outside,
			status: http.StatusConflict, code: "worktrees_unavailable"},
		{name: "registry mode requires a project even for startup checkout",
			srv: &serveServer{startupDir: repo, projectsEnabled: true}, path: repo,
			status: http.StatusBadRequest, code: "project_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding, err := tc.srv.resolveWorkspace(t.Context(), serveWorkspaceRequest{
				WorktreeDir: tc.path, ConstrainWorktree: true,
			})
			if tc.code == "" {
				must.NoErr(t, err)
			} else {
				var workspaceErr *serveWorkspaceError
				if !errors.As(err, &workspaceErr) || workspaceErr.Status != tc.status || workspaceErr.Code != tc.code {
					t.Fatalf("error = %v, want %d %s", err, tc.status, tc.code)
				}
			}
			if binding != tc.want {
				t.Fatalf("binding = %+v, want %+v", binding, tc.want)
			}
		})
	}
}

func TestResolveWorkspaceNoProjectCannotOverridePersistedProject(t *testing.T) {
	srv, store := newServeProjectTestServer(t)
	ctx := t.Context()
	project := &session.Project{Name: "Bound project", CanonicalDir: t.TempDir()}
	must.NoErr(t, store.CreateProject(ctx, project))
	sess := &session.Session{ID: "bound-project", Provider: "mock", Model: "mock", ProjectID: project.ID, CWD: project.CanonicalDir}
	must.NoErr(t, store.Create(ctx, sess))

	for _, tc := range []struct {
		name, projectID string
		status          int
		code            string
	}{
		{"explicit contradictory selection", " " + project.ID + " ", http.StatusBadRequest, "invalid_project_selection"},
		{"implicit persisted project", "  ", http.StatusConflict, "workspace_conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding, err := srv.resolveWorkspace(t.Context(), serveWorkspaceRequest{
				SessionID: sess.ID, ProjectID: tc.projectID, FirstPartyUI: true, AllowNoProject: true,
			})
			var workspaceErr *serveWorkspaceError
			if !errors.As(err, &workspaceErr) || workspaceErr.Status != tc.status || workspaceErr.Code != tc.code {
				t.Fatalf("error = %v, want %d %s", err, tc.status, tc.code)
			}
			if binding != (serveWorkspaceBinding{}) {
				t.Fatalf("refused selection returned a binding: %+v", binding)
			}
		})
	}
}
