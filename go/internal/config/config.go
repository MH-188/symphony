// Package config turns the raw WORKFLOW.md front-matter map into typed runtime
// Settings, applying defaults, $VAR/~ resolution, and validation (SPEC sections
// 5.3, 6.1-6.4). This is the single accessor for runtime settings; add config
// access here rather than reading the environment ad hoc elsewhere.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrInvalidConfig is returned for structurally invalid config values (wrong
// type, non-positive where positive is required). Missing dispatch-required
// fields are reported separately by ValidateDispatch.
var ErrInvalidConfig = errors.New("invalid_config")

// Settings is the typed runtime view of a workflow's front matter.
type Settings struct {
	Tracker   Tracker
	Polling   Polling
	Workspace Workspace
	Hooks     Hooks
	Agent     Agent
	Claude    Claude
	Server    Server
}

// Tracker is the issue-tracker config (SPEC section 5.3.1).
type Tracker struct {
	Kind           string
	Endpoint       string
	APIKey         string
	ProjectSlug    string
	RequiredLabels []string // normalized lowercase, trimmed
	ActiveStates   []string
	TerminalStates []string
}

// Polling is the poll-loop config (SPEC section 5.3.2).
type Polling struct {
	IntervalMS int
}

// Workspace is the workspace-root config (SPEC section 5.3.3).
type Workspace struct {
	Root string // absolute, normalized
}

// Hooks holds the workspace lifecycle hook scripts (SPEC section 5.3.4).
type Hooks struct {
	AfterCreate  string
	BeforeRun    string
	AfterRun     string
	BeforeRemove string
	TimeoutMS    int
}

// Agent holds dispatch/retry limits (SPEC section 5.3.5).
type Agent struct {
	MaxConcurrentAgents  int
	MaxTurns             int
	MaxRetryBackoffMS    int
	MaxConcurrentByState map[string]int // keys normalized lowercase
}

// Claude is the coding-agent (Claude Code CLI) config. It mirrors the SPEC
// section 5.3.6 codex block, retargeted to the Claude Code app-server.
type Claude struct {
	// Command is the shell command launched via `bash -lc` in the workspace
	// directory. It MUST speak the Claude Code stream-json protocol over stdio.
	Command       string
	TurnTimeoutMS int
	ReadTimeoutMS int
	// StallTimeoutMS is enforced by the orchestrator on event inactivity; <= 0
	// disables stall detection.
	StallTimeoutMS int
}

// Server is the OPTIONAL HTTP server extension config (SPEC section 13.7).
type Server struct {
	Port    int
	HasPort bool
}

// Defaults (SPEC section 6.4 cheat sheet).
const (
	DefaultLinearEndpoint  = "https://api.linear.app/graphql"
	DefaultPollIntervalMS  = 30000
	DefaultHookTimeoutMS   = 60000
	DefaultMaxConcurrent   = 10
	DefaultMaxTurns        = 20
	DefaultMaxRetryBackoff = 300000
	DefaultTurnTimeoutMS   = 3600000
	DefaultReadTimeoutMS   = 5000
	DefaultStallTimeoutMS  = 300000

	// DefaultClaudeCommand keeps a persistent claude process speaking stream-json
	// over stdio. bypassPermissions reflects this implementation's documented
	// high-trust posture (SPEC sections 10.5 and 15): the agent runs unattended
	// inside an isolated per-issue workspace.
	DefaultClaudeCommand = "claude --print --input-format stream-json --output-format stream-json --verbose --permission-mode bypassPermissions"
)

func defaultActiveStates() []string { return []string{"Todo", "In Progress"} }
func defaultTerminalStates() []string {
	return []string{"Closed", "Cancelled", "Canceled", "Duplicate", "Done"}
}

// Resolve builds typed Settings from a front-matter config map. baseDir is the
// directory containing WORKFLOW.md, used to resolve relative workspace.root.
func Resolve(cfg map[string]any, baseDir string) (*Settings, error) {
	s := &Settings{}

	tracker, _ := getMap(cfg, "tracker")
	s.Tracker.Kind = strings.TrimSpace(getString(tracker, "kind"))
	s.Tracker.Endpoint = getStringDefault(tracker, "endpoint", "")
	if s.Tracker.Endpoint == "" && s.Tracker.Kind == "linear" {
		s.Tracker.Endpoint = DefaultLinearEndpoint
	}
	s.Tracker.APIKey = expandVar(getString(tracker, "api_key"))
	s.Tracker.ProjectSlug = strings.TrimSpace(getString(tracker, "project_slug"))
	s.Tracker.RequiredLabels = normalizeLabels(getStringSlice(tracker, "required_labels"))
	s.Tracker.ActiveStates = getStringSliceDefault(tracker, "active_states", defaultActiveStates())
	s.Tracker.TerminalStates = getStringSliceDefault(tracker, "terminal_states", defaultTerminalStates())

	polling, _ := getMap(cfg, "polling")
	interval, err := getPositiveDefault(polling, "interval_ms", DefaultPollIntervalMS)
	if err != nil {
		return nil, err
	}
	s.Polling.IntervalMS = interval

	workspace, _ := getMap(cfg, "workspace")
	// Expand first so an unset/empty $VAR collapses to "" and falls back to the
	// default rather than silently yielding an empty (unsafe) workspace root.
	root := expandPath(getString(workspace, "root"), baseDir)
	if root == "" {
		root = filepath.Join(os.TempDir(), "symphony_workspaces")
	}
	s.Workspace.Root = root

	hooks, _ := getMap(cfg, "hooks")
	s.Hooks.AfterCreate = getString(hooks, "after_create")
	s.Hooks.BeforeRun = getString(hooks, "before_run")
	s.Hooks.AfterRun = getString(hooks, "after_run")
	s.Hooks.BeforeRemove = getString(hooks, "before_remove")
	hookTimeout, err := getIntDefault(hooks, "timeout_ms", DefaultHookTimeoutMS)
	if err != nil {
		return nil, err
	}
	if hookTimeout <= 0 {
		return nil, fmt.Errorf("%w: hooks.timeout_ms must be positive", ErrInvalidConfig)
	}
	s.Hooks.TimeoutMS = hookTimeout

	agent, _ := getMap(cfg, "agent")
	if s.Agent.MaxConcurrentAgents, err = getPositiveDefault(agent, "max_concurrent_agents", DefaultMaxConcurrent); err != nil {
		return nil, err
	}
	if s.Agent.MaxTurns, err = getPositiveDefault(agent, "max_turns", DefaultMaxTurns); err != nil {
		return nil, err
	}
	if s.Agent.MaxRetryBackoffMS, err = getPositiveDefault(agent, "max_retry_backoff_ms", DefaultMaxRetryBackoff); err != nil {
		return nil, err
	}
	s.Agent.MaxConcurrentByState = normalizeStateLimits(getMapRaw(agent, "max_concurrent_agents_by_state"))

	claude, _ := getMap(cfg, "claude")
	s.Claude.Command = getStringDefault(claude, "command", DefaultClaudeCommand)
	if s.Claude.TurnTimeoutMS, err = getIntDefault(claude, "turn_timeout_ms", DefaultTurnTimeoutMS); err != nil {
		return nil, err
	}
	if s.Claude.ReadTimeoutMS, err = getIntDefault(claude, "read_timeout_ms", DefaultReadTimeoutMS); err != nil {
		return nil, err
	}
	if s.Claude.StallTimeoutMS, err = getIntDefault(claude, "stall_timeout_ms", DefaultStallTimeoutMS); err != nil {
		return nil, err
	}

	server, _ := getMap(cfg, "server")
	if port, ok, perr := getIntOptional(server, "port"); perr != nil {
		return nil, perr
	} else if ok {
		s.Server.Port = port
		s.Server.HasPort = true
	}

	return s, nil
}

// ValidateDispatch performs the SPEC section 6.3 dispatch preflight checks.
func (s *Settings) ValidateDispatch() error {
	if s.Tracker.Kind == "" {
		return fmt.Errorf("%w: tracker.kind is required", ErrInvalidConfig)
	}
	if s.Tracker.Kind != "linear" {
		return fmt.Errorf("%w: unsupported_tracker_kind: %q", ErrInvalidConfig, s.Tracker.Kind)
	}
	if s.Tracker.APIKey == "" {
		return fmt.Errorf("%w: missing_tracker_api_key", ErrInvalidConfig)
	}
	if s.Tracker.ProjectSlug == "" {
		return fmt.Errorf("%w: missing_tracker_project_slug", ErrInvalidConfig)
	}
	if strings.TrimSpace(s.Claude.Command) == "" {
		return fmt.Errorf("%w: claude.command is required", ErrInvalidConfig)
	}
	return nil
}

func normalizeLabels(in []string) []string {
	out := make([]string, 0, len(in))
	for _, l := range in {
		out = append(out, strings.ToLower(strings.TrimSpace(l)))
	}
	return out
}

func normalizeStateLimits(raw map[string]any) map[string]int {
	out := map[string]int{}
	for k, v := range raw {
		n, ok := toInt(v)
		if !ok || n <= 0 {
			continue // invalid entries are ignored (SPEC section 5.3.5)
		}
		out[strings.ToLower(strings.TrimSpace(k))] = n
	}
	return out
}
