// Package workspace creates and manages the isolated per-issue workspace
// directory under the configured workspace root, and runs the workspace
// lifecycle hooks. Workspace safety is critical: the coding-agent cwd must be
// the per-issue workspace and workspaces must stay under the root (SPEC
// section 9).
package workspace

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"symphony/go/internal/config"
)

// Workspace is the filesystem workspace assigned to one issue identifier
// (SPEC section 4.1.4).
type Workspace struct {
	Path       string // absolute
	Key        string // sanitized issue identifier
	CreatedNow bool   // true only when this call created the directory
}

// scriptRunner runs a hook script in dir with a timeout. Injectable for tests.
type scriptRunner func(script, dir string, timeout time.Duration) (string, error)

// Manager owns workspace creation, hook execution, and cleanup for one
// workspace root + hook configuration snapshot.
type Manager struct {
	root   string
	hooks  config.Hooks
	logger *slog.Logger
	run    scriptRunner
}

// New returns a Manager rooted at the (already absolute, normalized) workspace
// root. A nil logger falls back to slog.Default().
func New(root string, hooks config.Hooks, logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{root: root, hooks: hooks, logger: logger, run: runScript}
}

// Root returns the absolute workspace root this manager operates under.
func (m *Manager) Root() string { return m.root }

// CreateForIssue ensures the per-issue workspace directory exists and runs the
// after_create hook when (and only when) the directory was newly created.
// after_create failure is fatal and removes the freshly created directory
// (SPEC sections 9.2, 9.3, 9.4).
func (m *Manager) CreateForIssue(identifier string) (*Workspace, error) {
	path, err := WorkspacePath(m.root, identifier)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(m.root, 0o755); err != nil {
		return nil, fmt.Errorf("ensure workspace root: %w", err)
	}

	createdNow := false
	switch info, statErr := os.Stat(path); {
	case statErr == nil:
		if !info.IsDir() {
			return nil, fmt.Errorf("workspace path exists and is not a directory: %s", path)
		}
	case os.IsNotExist(statErr):
		if mkErr := os.Mkdir(path, 0o755); mkErr != nil {
			if !os.IsExist(mkErr) {
				return nil, fmt.Errorf("create workspace: %w", mkErr)
			}
			// Lost a race; another creator won. Treat as reuse.
		} else {
			createdNow = true
		}
	default:
		return nil, fmt.Errorf("stat workspace: %w", statErr)
	}

	// Re-validate containment after symlink resolution: a symlink planted at the
	// workspace path could otherwise escape the root despite the lexical check.
	if err := verifyResolvedContainment(m.root, path); err != nil {
		return nil, err
	}

	ws := &Workspace{Path: path, Key: SanitizeKey(identifier), CreatedNow: createdNow}

	if createdNow {
		if _, err := m.runHook("after_create", m.hooks.AfterCreate, ws.Path); err != nil {
			// Remove the partially prepared brand-new workspace (SPEC section 9.3).
			_ = os.RemoveAll(ws.Path)
			return nil, fmt.Errorf("after_create hook: %w", err)
		}
	}
	return ws, nil
}

// BeforeRun runs the before_run hook before launching the coding agent. Failure
// or timeout is fatal to the current attempt (SPEC section 9.4).
func (m *Manager) BeforeRun(ws *Workspace) error {
	if _, err := m.runHook("before_run", m.hooks.BeforeRun, ws.Path); err != nil {
		return fmt.Errorf("before_run hook: %w", err)
	}
	return nil
}

// AfterRun runs the after_run hook after each attempt. Failure or timeout is
// logged and ignored (SPEC section 9.4).
func (m *Manager) AfterRun(ws *Workspace) {
	_, _ = m.runHook("after_run", m.hooks.AfterRun, ws.Path)
}

// Remove runs the before_remove hook (if the directory exists) and deletes the
// workspace directory. before_remove failure is logged and ignored; cleanup
// proceeds regardless (SPEC section 9.4).
func (m *Manager) Remove(identifier string) error {
	path, err := WorkspacePath(m.root, identifier)
	if err != nil {
		return err
	}
	if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
		_, _ = m.runHook("before_remove", m.hooks.BeforeRemove, path)
	}
	return os.RemoveAll(path)
}

// runHook executes one hook script, logging start and failures. An empty script
// is a no-op success. Output is already truncated for logging by runScript.
func (m *Manager) runHook(name, script, dir string) (string, error) {
	if script == "" {
		return "", nil
	}
	timeout := time.Duration(m.hooks.TimeoutMS) * time.Millisecond
	m.logger.Info("hook start", "hook", name, "dir", dir)
	out, err := m.run(script, dir, timeout)
	if err != nil {
		m.logger.Error("hook failed", "hook", name, "dir", dir, "error", err.Error(), "output", out)
	}
	return out, err
}
