package serve

import (
	"context"
	"log"
	"path/filepath"
	"strings"

	"github.com/term-llm/term-llm/internal/llm"
	"github.com/term-llm/term-llm/internal/session"
	"github.com/term-llm/term-llm/internal/worktree"
)

type persistedRuntimeModel struct {
	providerName, providerKey, model, effort, mode string
	writeMode                                      bool // An explicit empty mode clears the stored setting.
}

func resolvePersistedRuntimeModel(rt *serveRuntime, clientModel, clientEffort, mode string, writeMode bool) persistedRuntimeModel {
	key := strings.TrimSpace(rt.providerKey)
	name := key
	if rt.provider != nil {
		if displayName := strings.TrimSpace(rt.provider.Name()); displayName != "" {
			name = displayName
		}
	}
	// Persist the client's first-message choice, using the runtime default only
	// when no model was requested.
	model := strings.TrimSpace(clientModel)
	if model == "" {
		model = strings.TrimSpace(rt.defaultModel)
	}
	model, effort := normalizeProviderModelEffort(key, model, strings.TrimSpace(clientEffort))
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !writeMode || (mode != "standard" && mode != "pro") || !llm.SupportsReasoningMode(key, model) {
		mode = ""
	}
	return persistedRuntimeModel{providerName: name, providerKey: key, model: model, effort: effort, mode: mode, writeMode: writeMode}
}

func reconcilePersistedRuntimeSettings(sessionID string, sess *session.Session, rt *serveRuntime, m persistedRuntimeModel) (changed bool) {
	if selected := rt.inputs.Load(); selected != nil && sess.Tools != selected.Tools {
		sess.Tools = selected.Tools
		changed = true
	}
	persistedAgent, runtimeAgent := normalizeRuntimeAgent(sess.Agent), runtimeAgentName(rt)
	switch {
	case persistedAgent == runtimeAgent:
	case runtimeAgent == "":
		// Omission cannot clear a durable agent identity on restart.
		log.Printf("[serve] refusing implicit agent downgrade for %s: persisted=%q runtime=%q", sessionID, persistedAgent, runtimeAgent)
	default:
		sess.Agent = runtimeAgent
		changed = true
	}
	if strings.TrimSpace(sess.Provider) != m.providerName || strings.TrimSpace(sess.ProviderKey) != m.providerKey || strings.TrimSpace(sess.Model) != m.model {
		sess.Provider, sess.ProviderKey, sess.Model = m.providerName, m.providerKey, m.model
		sess.LastContextWindow = 0
		changed = true
	}
	if strings.TrimSpace(sess.ReasoningEffort) != m.effort {
		sess.ReasoningEffort = m.effort
		changed = true
	}
	if m.writeMode && strings.ToLower(strings.TrimSpace(sess.ReasoningMode)) != m.mode {
		sess.ReasoningMode = m.mode
		changed = true
	}
	return changed
}

// An explicit directory is either the startup Git root or a worktree, never both.
func (s *serveServer) resolvePersistedRuntimeWorktree(sessionID, dir string) (string, string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", ""
	}
	wt, err := worktree.Get(dir)
	if err != nil {
		log.Printf("[serve] invalid worktree_dir %q for %s: %v", dir, sessionID, err)
		return "", ""
	}
	if root, err := s.currentGitRoot(); err == nil && sameServePath(wt.Dir, root) {
		return root, ""
	}
	return "", wt.Dir
}

// Only the first-party UI requests a default root, and only for a new or
// unbound web session. API omission must leave the workspace unbound.
func (s *serveServer) defaultPersistedRuntimeRoot(sess *session.Session) string {
	if sess != nil && (sess.Origin != session.OriginWeb || strings.TrimSpace(sess.CWD) != "" || strings.TrimSpace(sess.WorktreeDir) != "") {
		return ""
	}
	if root, err := s.currentGitRoot(); err == nil {
		return root
	}
	return ""
}

// The requested root and worktree are mutually exclusive. A persisted worktree
// takes precedence and is restored even if the request supplies no workspace.
func reconcilePersistedRuntimeWorkspace(sessionID string, sess *session.Session, root, worktreeDir string) (acceptedRoot, acceptedWorktree string, changed bool) {
	boundWorktree := strings.TrimSpace(sess.WorktreeDir)
	if root != "" {
		if boundWorktree != "" {
			log.Printf("[serve] ignoring conflicting root directory %q for %s already bound to worktree %q", root, sessionID, boundWorktree)
			return "", boundWorktree, false
		}
		cwdEmpty := strings.TrimSpace(sess.CWD) == ""
		if !cwdEmpty && !sameServePath(sess.CWD, root) {
			log.Printf("[serve] ignoring conflicting root directory %q for %s already bound to %q", root, sessionID, sess.CWD)
			return "", "", false
		}
		if cwdEmpty || filepath.Clean(sess.CWD) != filepath.Clean(root) {
			sess.CWD = root
			return root, "", true
		}
		return root, "", false
	}

	switch {
	case worktreeDir == "":
		return "", boundWorktree, false
	case boundWorktree == "":
		sess.WorktreeDir, sess.CWD = worktreeDir, worktreeDir
		return "", worktreeDir, true
	case !sameServePath(boundWorktree, worktreeDir):
		log.Printf("[serve] ignoring conflicting worktree_dir %q for %s already bound to %q", worktreeDir, sessionID, boundWorktree)
		return "", boundWorktree, false
	}
	if filepath.Clean(sess.WorktreeDir) != filepath.Clean(worktreeDir) {
		sess.WorktreeDir = worktreeDir
		changed = true
	}
	if strings.TrimSpace(sess.CWD) == "" || (sameServePath(sess.CWD, worktreeDir) && filepath.Clean(sess.CWD) != filepath.Clean(worktreeDir)) {
		sess.CWD = worktreeDir
		changed = true
	}
	return "", worktreeDir, changed
}

func applyPersistedRuntimeWorkspace(ctx context.Context, store session.Store, sessionID string, rt *serveRuntime, root, worktreeDir string) {
	if worktreeDir != "" {
		applyRuntimeWorktreeBaseDir(ctx, store, sessionID, rt, worktreeDir)
	} else if root != "" {
		applyRuntimeRootBaseDir(ctx, store, sessionID, rt, root)
	}
}
