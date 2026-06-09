// Package runtime holds the live workflow configuration and hot-reloads it when
// WORKFLOW.md changes (SPEC section 6.2). Consumers read the current snapshot via
// Current(); a bad reload keeps the last known good snapshot and logs the error
// instead of crashing.
package runtime

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"

	"symphony/go/internal/agent/prompt"
	"symphony/go/internal/config"
	"symphony/go/internal/workflow"
)

// Workflow is an immutable resolved snapshot.
type Workflow struct {
	Settings *config.Settings
	Renderer *prompt.Renderer
}

// Store holds the current Workflow and reloads it on file change.
type Store struct {
	path    string
	baseDir string
	logger  *slog.Logger

	mu      sync.RWMutex
	current *Workflow
}

// Load reads and validates the workflow file once. A bad workflow returns an
// error, which the caller uses to fail startup (SPEC section 6.2: a bad config
// at startup prevents boot).
func Load(path string, logger *slog.Logger) (*Store, error) {
	if logger == nil {
		logger = slog.Default()
	}
	wf, err := build(path)
	if err != nil {
		return nil, err
	}
	return &Store{
		path:    path,
		baseDir: filepath.Dir(path),
		logger:  logger,
		current: wf,
	}, nil
}

// NewStatic returns a non-watching store wrapping a fixed snapshot (tests and
// callers that do not need reload).
func NewStatic(settings *config.Settings, renderer *prompt.Renderer) *Store {
	return &Store{
		logger:  slog.Default(),
		current: &Workflow{Settings: settings, Renderer: renderer},
	}
}

// Current returns the live snapshot. Always non-nil after Load/NewStatic.
func (s *Store) Current() *Workflow {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// Settings is a convenience accessor for the current settings.
func (s *Store) Settings() *config.Settings { return s.Current().Settings }

// Renderer is a convenience accessor for the current prompt renderer.
func (s *Store) Renderer() *prompt.Renderer { return s.Current().Renderer }

// Watch blocks watching the workflow file's directory and reloading on change
// until ctx is cancelled. It is a no-op for a static store (empty path).
func (s *Store) Watch(ctx context.Context) {
	if s.path == "" {
		return
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		s.logger.Error("workflow watch disabled: cannot create watcher", "error", err.Error())
		return
	}
	defer watcher.Close()

	// Watch the directory so editor replace-on-save (rename/create) is observed.
	if err := watcher.Add(s.baseDir); err != nil {
		s.logger.Error("workflow watch disabled: cannot watch dir", "dir", s.baseDir, "error", err.Error())
		return
	}

	var debounce *time.Timer
	fire := make(chan struct{}, 1)

	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if filepath.Clean(event.Name) != filepath.Clean(s.path) {
				continue
			}
			// Coalesce bursts of events from a single save.
			if debounce != nil {
				debounce.Stop()
			}
			debounce = time.AfterFunc(100*time.Millisecond, func() {
				select {
				case fire <- struct{}{}:
				default:
				}
			})
		case <-fire:
			s.reload()
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			s.logger.Warn("workflow watch error", "error", err.Error())
		}
	}
}

// reload rebuilds the snapshot; on failure it keeps the last known good one and
// emits an operator-visible error (SPEC section 6.2).
func (s *Store) reload() {
	wf, err := build(s.path)
	if err != nil {
		s.logger.Error("workflow reload failed; keeping last known good configuration", "error", err.Error())
		return
	}
	s.mu.Lock()
	s.current = wf
	s.mu.Unlock()
	s.logger.Info("workflow reloaded",
		"poll_interval_ms", wf.Settings.Polling.IntervalMS,
		"max_concurrent_agents", wf.Settings.Agent.MaxConcurrentAgents)
}

// build parses, resolves, renders, and validates a workflow file.
func build(path string) (*Workflow, error) {
	def, err := workflow.Load(path)
	if err != nil {
		return nil, err
	}
	settings, err := config.Resolve(def.Config, filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err := settings.ValidateDispatch(); err != nil {
		return nil, err
	}
	renderer, err := prompt.New(def.PromptTemplate)
	if err != nil {
		return nil, err
	}
	return &Workflow{Settings: settings, Renderer: renderer}, nil
}
