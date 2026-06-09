// Package agent wires a workspace, prompt, and Claude session into one
// end-to-end issue run (SPEC sections 10.7 and 16.5). The orchestrator dispatches
// an AgentRunner per issue and converts its outcome into state transitions.
package agent

import (
	"context"
	"log/slog"
	"time"

	"symphony/go/internal/agent/claude"
	"symphony/go/internal/agent/prompt"
	"symphony/go/internal/runtime"
	"symphony/go/internal/tracker"
	"symphony/go/internal/workspace"
)

// ContinuationGuidance is sent for in-worker continuation turns instead of
// resending the original rendered prompt, which is already in thread history
// (SPEC sections 7.1 and 10.2).
const ContinuationGuidance = "Continue working on this issue in the same workspace. " +
	"When the work is complete, move the issue to its next handoff state in the tracker. " +
	"If nothing remains to do, stop."

// Runner runs a single issue end-to-end. emit receives the session's events.
type Runner interface {
	Run(ctx context.Context, issue tracker.Issue, attempt *int, emit func(claude.Event)) error
}

// AgentRunner is the production Runner backed by Claude Code. It reads the live
// workflow snapshot from Store at the start of each run; a reload during a run
// does not affect that in-flight run (SPEC section 6.2).
type AgentRunner struct {
	Store   *runtime.Store
	Tracker tracker.Tracker
	Logger  *slog.Logger
}

// Run executes the workspace lifecycle and the multi-turn Claude session for one
// issue. Any error fails the worker attempt; the orchestrator decides retries.
func (r *AgentRunner) Run(ctx context.Context, issue tracker.Issue, attempt *int, emit func(claude.Event)) error {
	wf := r.Store.Current()
	cfg := wf.Settings
	renderer := wf.Renderer

	workspaces := workspace.New(cfg.Workspace.Root, cfg.Hooks, r.Logger)
	ws, err := workspaces.CreateForIssue(issue.Identifier)
	if err != nil {
		return err
	}
	if err := workspaces.BeforeRun(ws); err != nil {
		return err
	}
	defer workspaces.AfterRun(ws)

	client, err := claude.Start(claude.Options{
		Command:       cfg.Claude.Command,
		WorkspacePath: ws.Path,
		ReadTimeout:   millis(cfg.Claude.ReadTimeoutMS),
		TurnTimeout:   millis(cfg.Claude.TurnTimeoutMS),
		Logger:        r.Logger,
		OnEvent:       emit,
	})
	if err != nil {
		return err
	}
	defer client.Stop()

	// Cancellation (stall/terminal stop) stops the session, unblocking RunTurn.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		select {
		case <-ctx.Done():
			_ = client.Stop()
		case <-watchDone:
		}
	}()

	maxTurns := cfg.Agent.MaxTurns
	activeStates := cfg.Tracker.ActiveStates

	for turn := 1; ; turn++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		promptText, err := buildTurnPrompt(renderer, issue, attempt, turn)
		if err != nil {
			return err
		}
		if err := client.RunTurn(promptText); err != nil {
			return err
		}

		refreshed, err := r.Tracker.FetchIssueStatesByIDs([]string{issue.ID})
		if err != nil {
			return err
		}
		if len(refreshed) > 0 {
			issue.State = refreshed[0].State
			issue.Labels = refreshed[0].Labels
		}

		if !tracker.StateIn(issue.State, activeStates) {
			return nil
		}
		if turn >= maxTurns {
			return nil
		}
	}
}

// buildTurnPrompt renders the full prompt for the first turn and sends only
// continuation guidance afterwards (SPEC section 16.5).
func buildTurnPrompt(renderer *prompt.Renderer, issue tracker.Issue, attempt *int, turn int) (string, error) {
	if turn == 1 {
		return renderer.Render(issue, attempt)
	}
	return ContinuationGuidance, nil
}

func millis(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }
