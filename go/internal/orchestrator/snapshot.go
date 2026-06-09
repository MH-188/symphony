package orchestrator

import (
	"encoding/json"
	"time"
)

// Snapshot and the row types are the JSON-serializable runtime view consumed by
// the HTTP API (SPEC sections 13.3, 13.7.2). They are built on the loop goroutine
// via query() so reads never race with state mutation.

type TokenSnapshot struct {
	Input          int     `json:"input_tokens"`
	Output         int     `json:"output_tokens"`
	Total          int     `json:"total_tokens"`
	SecondsRunning float64 `json:"seconds_running"`
}

type TokenCounts struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
	Total  int `json:"total_tokens"`
}

type RunningRow struct {
	IssueID         string      `json:"issue_id"`
	IssueIdentifier string      `json:"issue_identifier"`
	IssueURL        string      `json:"issue_url,omitempty"`
	State           string      `json:"state"`
	SessionID       string      `json:"session_id"`
	TurnCount       int         `json:"turn_count"`
	LastEvent       string      `json:"last_event"`
	LastMessage     string      `json:"last_message"`
	StartedAt       time.Time   `json:"started_at"`
	LastEventAt     time.Time   `json:"last_event_at"`
	Tokens          TokenCounts `json:"tokens"`
}

type RetryRow struct {
	IssueID         string    `json:"issue_id"`
	IssueIdentifier string    `json:"issue_identifier"`
	IssueURL        string    `json:"issue_url,omitempty"`
	Attempt         int       `json:"attempt"`
	DueAt           time.Time `json:"due_at"`
	Error           string    `json:"error,omitempty"`
}

type Counts struct {
	Running  int `json:"running"`
	Retrying int `json:"retrying"`
}

type Snapshot struct {
	GeneratedAt time.Time       `json:"generated_at"`
	Counts      Counts          `json:"counts"`
	Running     []RunningRow    `json:"running"`
	Retrying    []RetryRow      `json:"retrying"`
	Totals      TokenSnapshot   `json:"codex_totals"`
	RateLimits  json.RawMessage `json:"rate_limits"`
}

// IssueDetail is the per-issue debug view (SPEC section 13.7.2).
type IssueDetail struct {
	IssueIdentifier string      `json:"issue_identifier"`
	IssueID         string      `json:"issue_id"`
	Status          string      `json:"status"` // running | retrying
	Running         *RunningRow `json:"running"`
	Retry           *RetryRow   `json:"retry"`
}

// query runs fn against the authoritative state on the loop goroutine.
func (o *Orchestrator) query(fn func(*State)) {
	done := make(chan struct{})
	o.enqueue(queryMsg{fn: fn, done: done})
	<-done
}

// Snapshot returns the current runtime state for observability.
func (o *Orchestrator) Snapshot() Snapshot {
	now := o.now()
	var snap Snapshot
	o.query(func(s *State) {
		snap.GeneratedAt = now
		snap.RateLimits = s.rateLimits

		// Live runtime: cumulative ended-session seconds + active elapsed.
		seconds := s.tokenTotals.SecondsRunning
		for _, e := range s.running {
			seconds += now.Sub(e.StartedAt).Seconds()
			snap.Running = append(snap.Running, runningRow(e))
		}
		for _, r := range s.retryAttempts {
			snap.Retrying = append(snap.Retrying, retryRow(r))
		}
		snap.Counts = Counts{Running: len(s.running), Retrying: len(s.retryAttempts)}
		snap.Totals = TokenSnapshot{
			Input:          s.tokenTotals.Input,
			Output:         s.tokenTotals.Output,
			Total:          s.tokenTotals.Total,
			SecondsRunning: seconds,
		}
	})
	return snap
}

// IssueDetail returns runtime detail for one issue identifier, or ok=false.
func (o *Orchestrator) IssueDetail(identifier string) (IssueDetail, bool) {
	var detail IssueDetail
	found := false
	o.query(func(s *State) {
		for _, e := range s.running {
			if e.Identifier == identifier {
				row := runningRow(e)
				detail = IssueDetail{IssueIdentifier: identifier, IssueID: e.Issue.ID, Status: "running", Running: &row}
				found = true
				return
			}
		}
		for id, r := range s.retryAttempts {
			if r.Identifier == identifier {
				row := retryRow(r)
				row.IssueID = id
				detail = IssueDetail{IssueIdentifier: identifier, IssueID: id, Status: "retrying", Retry: &row}
				found = true
				return
			}
		}
	})
	return detail, found
}

// RequestRefresh queues an immediate poll + reconcile cycle (SPEC section 13.7.2).
func (o *Orchestrator) RequestRefresh() { o.enqueue(tickMsg{}) }

func runningRow(e *RunningEntry) RunningRow {
	return RunningRow{
		IssueID:         e.Issue.ID,
		IssueIdentifier: e.Identifier,
		IssueURL:        e.Issue.URL,
		State:           e.Issue.State,
		SessionID:       e.SessionID,
		TurnCount:       e.TurnCount,
		LastEvent:       e.LastEvent,
		LastMessage:     e.LastMessage,
		StartedAt:       e.StartedAt,
		LastEventAt:     e.LastEventAt,
		Tokens:          TokenCounts{Input: e.Input, Output: e.Output, Total: e.Total},
	}
}

func retryRow(r *RetryEntry) RetryRow {
	return RetryRow{
		IssueIdentifier: r.Identifier,
		Attempt:         r.Attempt,
		DueAt:           r.DueAt,
		Error:           r.Err,
	}
}
