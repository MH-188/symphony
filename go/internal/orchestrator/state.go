package orchestrator

import (
	"context"
	"encoding/json"
	"math"
	"sort"
	"time"

	"symphony/go/internal/config"
	"symphony/go/internal/tracker"
)

// RunningEntry tracks one running worker (SPEC sections 4.1.6, 4.1.8).
type RunningEntry struct {
	Identifier   string
	Issue        tracker.Issue
	StartedAt    time.Time
	RetryAttempt int // normalized: 0 for first run, >=1 for retry/continuation
	SessionID    string
	LastEvent    string
	LastMessage  string
	LastEventAt  time.Time
	TurnCount    int
	Input        int
	Output       int
	Total        int

	cancel context.CancelFunc
}

// RetryEntry is a scheduled retry (SPEC section 4.1.7).
type RetryEntry struct {
	Identifier string
	Attempt    int
	DueAt      time.Time
	Err        string

	timer *time.Timer
}

// TokenTotals aggregates token/runtime usage (SPEC section 4.1.8).
type TokenTotals struct {
	Input          int
	Output         int
	Total          int
	SecondsRunning float64
}

// State is the single authoritative orchestrator state, mutated only by the run
// loop goroutine (SPEC section 7).
type State struct {
	running       map[string]*RunningEntry
	claimed       map[string]bool
	retryAttempts map[string]*RetryEntry
	completed     map[string]bool
	tokenTotals   TokenTotals
	rateLimits    json.RawMessage
}

func newState() *State {
	return &State{
		running:       map[string]*RunningEntry{},
		claimed:       map[string]bool{},
		retryAttempts: map[string]*RetryEntry{},
		completed:     map[string]bool{},
	}
}

func (s *State) runningCount() int { return len(s.running) }

func (s *State) runningCountByState(state string) int {
	norm := tracker.NormalizeState(state)
	n := 0
	for _, e := range s.running {
		if tracker.NormalizeState(e.Issue.State) == norm {
			n++
		}
	}
	return n
}

// availableSlots is the remaining global concurrency (SPEC section 8.3).
func (s *State) availableSlots(cfg *config.Settings) int {
	return max(cfg.Agent.MaxConcurrentAgents-s.runningCount(), 0)
}

// stateSlotAvailable reports whether a per-state slot is free for state
// (SPEC section 8.3). Falls back to the global limit when no override exists.
func (s *State) stateSlotAvailable(cfg *config.Settings, state string) bool {
	limit := cfg.Agent.MaxConcurrentAgents
	if v, ok := cfg.Agent.MaxConcurrentByState[tracker.NormalizeState(state)]; ok {
		limit = v
	}
	return s.runningCountByState(state) < limit
}

// isEligible applies the non-slot candidate selection rules (SPEC section 8.2).
func isEligible(issue tracker.Issue, cfg *config.Settings, s *State) bool {
	if issue.ID == "" || issue.Identifier == "" || issue.Title == "" || issue.State == "" {
		return false
	}
	if !tracker.StateIn(issue.State, cfg.Tracker.ActiveStates) {
		return false
	}
	if tracker.StateIn(issue.State, cfg.Tracker.TerminalStates) {
		return false
	}
	if !issue.HasAllLabels(cfg.Tracker.RequiredLabels) {
		return false
	}
	if s.running[issue.ID] != nil || s.claimed[issue.ID] {
		return false
	}
	if tracker.NormalizeState(issue.State) == "todo" && hasNonTerminalBlocker(issue, cfg) {
		return false
	}
	return true
}

// hasNonTerminalBlocker reports whether any blocker is not in a terminal state
// (SPEC section 8.2 Todo blocker rule).
func hasNonTerminalBlocker(issue tracker.Issue, cfg *config.Settings) bool {
	for _, b := range issue.BlockedBy {
		if !tracker.StateIn(b.State, cfg.Tracker.TerminalStates) {
			return true
		}
	}
	return false
}

// sortForDispatch orders issues by priority asc (nil last), then oldest
// created_at (nil last), then identifier (SPEC section 8.2).
func sortForDispatch(issues []tracker.Issue) {
	sort.SliceStable(issues, func(i, j int) bool {
		pi, pj := priorityValue(issues[i].Priority), priorityValue(issues[j].Priority)
		if pi != pj {
			return pi < pj
		}
		ci, cj := createdValue(issues[i].CreatedAt), createdValue(issues[j].CreatedAt)
		if !ci.Equal(cj) {
			return ci.Before(cj)
		}
		return issues[i].Identifier < issues[j].Identifier
	})
}

func priorityValue(p *int) int {
	if p == nil {
		return math.MaxInt // unknown sorts last
	}
	return *p
}

func createdValue(t *time.Time) time.Time {
	if t == nil {
		return time.Unix(1<<62, 0) // far future: nil sorts last
	}
	return *t
}
