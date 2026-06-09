package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestResolveDefaults(t *testing.T) {
	cfg := map[string]any{
		"tracker": map[string]any{"kind": "linear"},
	}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Tracker.Endpoint != DefaultLinearEndpoint {
		t.Errorf("endpoint = %q", s.Tracker.Endpoint)
	}
	if s.Polling.IntervalMS != DefaultPollIntervalMS {
		t.Errorf("interval = %d", s.Polling.IntervalMS)
	}
	if s.Agent.MaxConcurrentAgents != DefaultMaxConcurrent || s.Agent.MaxTurns != DefaultMaxTurns {
		t.Errorf("agent defaults = %+v", s.Agent)
	}
	if s.Claude.Command != DefaultClaudeCommand {
		t.Errorf("claude command = %q", s.Claude.Command)
	}
	want := []string{"Todo", "In Progress"}
	if len(s.Tracker.ActiveStates) != len(want) {
		t.Errorf("active states = %v", s.Tracker.ActiveStates)
	}
}

func TestResolveEnvVarAPIKey(t *testing.T) {
	t.Setenv("MY_LINEAR_KEY", "secret-token")
	cfg := map[string]any{
		"tracker": map[string]any{"kind": "linear", "api_key": "$MY_LINEAR_KEY", "project_slug": "p"},
	}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Tracker.APIKey != "secret-token" {
		t.Errorf("api key = %q", s.Tracker.APIKey)
	}
}

func TestResolveRelativeWorkspaceRoot(t *testing.T) {
	cfg := map[string]any{"workspace": map[string]any{"root": "ws"}}
	s, err := Resolve(cfg, "/base/dir")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Workspace.Root != filepath.Join("/base/dir", "ws") {
		t.Errorf("workspace root = %q", s.Workspace.Root)
	}
}

func TestResolveWorkspaceRootUnsetVarFallsBackToDefault(t *testing.T) {
	// An unset $VAR must collapse to the temp default, not an empty root.
	cfg := map[string]any{"workspace": map[string]any{"root": "$SYMPHONY_WS_UNSET"}}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Workspace.Root == "" {
		t.Fatal("workspace root must not be empty")
	}
	if !filepath.IsAbs(s.Workspace.Root) {
		t.Errorf("workspace root not absolute: %q", s.Workspace.Root)
	}
}

func TestResolveNonPositivePollInterval(t *testing.T) {
	for _, v := range []int{0, -1} {
		cfg := map[string]any{"polling": map[string]any{"interval_ms": v}}
		if _, err := Resolve(cfg, "/base"); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("interval_ms=%d: expected ErrInvalidConfig, got %v", v, err)
		}
	}
}

func TestResolveNonPositiveRetryBackoff(t *testing.T) {
	cfg := map[string]any{"agent": map[string]any{"max_retry_backoff_ms": 0}}
	if _, err := Resolve(cfg, "/base"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

func TestResolveStallTimeoutAllowsNonPositive(t *testing.T) {
	// stall_timeout_ms <= 0 disables stall detection and must remain valid.
	cfg := map[string]any{"claude": map[string]any{"stall_timeout_ms": 0}}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if s.Claude.StallTimeoutMS != 0 {
		t.Errorf("stall timeout = %d", s.Claude.StallTimeoutMS)
	}
}

func TestResolveRequiredLabelsNormalized(t *testing.T) {
	cfg := map[string]any{
		"tracker": map[string]any{"required_labels": []any{"  Symphony ", "BUG"}},
	}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got := s.Tracker.RequiredLabels
	if len(got) != 2 || got[0] != "symphony" || got[1] != "bug" {
		t.Errorf("labels = %v", got)
	}
}

func TestResolveStateLimitsNormalized(t *testing.T) {
	cfg := map[string]any{
		"agent": map[string]any{"max_concurrent_agents_by_state": map[string]any{
			"In Progress": 2,
			"Todo":        0,   // ignored: non-positive
			"Bad":         "x", // ignored: non-numeric
		}},
	}
	s, err := Resolve(cfg, "/base")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(s.Agent.MaxConcurrentByState) != 1 || s.Agent.MaxConcurrentByState["in progress"] != 2 {
		t.Errorf("state limits = %v", s.Agent.MaxConcurrentByState)
	}
}

func TestResolveInvalidInt(t *testing.T) {
	cfg := map[string]any{"polling": map[string]any{"interval_ms": "nope"}}
	if _, err := Resolve(cfg, "/base"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

func TestResolveNonPositiveMaxTurns(t *testing.T) {
	cfg := map[string]any{"agent": map[string]any{"max_turns": 0}}
	if _, err := Resolve(cfg, "/base"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

func TestValidateDispatch(t *testing.T) {
	cases := []struct {
		name string
		cfg  map[string]any
		ok   bool
	}{
		{"missing kind", map[string]any{}, false},
		{"unsupported kind", map[string]any{"tracker": map[string]any{"kind": "jira", "api_key": "k", "project_slug": "p"}}, false},
		{"missing api key", map[string]any{"tracker": map[string]any{"kind": "linear", "project_slug": "p"}}, false},
		{"missing slug", map[string]any{"tracker": map[string]any{"kind": "linear", "api_key": "k"}}, false},
		{"valid", map[string]any{"tracker": map[string]any{"kind": "linear", "api_key": "k", "project_slug": "p"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Resolve(tc.cfg, "/base")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			err = s.ValidateDispatch()
			if tc.ok && err != nil {
				t.Errorf("expected valid, got %v", err)
			}
			if !tc.ok && err == nil {
				t.Errorf("expected error")
			}
		})
	}
}
