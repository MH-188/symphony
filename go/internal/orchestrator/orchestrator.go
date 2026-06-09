// Package orchestrator is the control center: a single goroutine owns all
// scheduling state and serializes every mutation through one command channel,
// mirroring the SPEC's single-authority orchestrator (sections 7, 8, 16).
// Worker goroutines report outcomes back as messages; they never touch state.
package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"symphony/go/internal/agent"
	"symphony/go/internal/agent/claude"
	"symphony/go/internal/config"
	"symphony/go/internal/runtime"
	"symphony/go/internal/tracker"
	"symphony/go/internal/workspace"
)

const continuationDelay = 1000 * time.Millisecond

// Command messages processed by the run loop.
type (
	tickMsg       struct{}
	retryMsg      struct{ issueID string }
	workerExitMsg struct {
		issueID string
		err     error
	}
	workerEventMsg struct {
		issueID string
		ev      claude.Event
	}
	queryMsg struct {
		fn   func(*State)
		done chan struct{}
	}
)

// Orchestrator runs the poll/dispatch/reconcile loop. Live configuration is read
// from store so WORKFLOW.md reloads take effect on subsequent operations.
type Orchestrator struct {
	store   *runtime.Store
	tracker tracker.Tracker
	runner  agent.Runner
	logger  *slog.Logger
	now     func() time.Time

	cmds    chan any
	stopCh  chan struct{}
	doneCh  chan struct{}
	state   *State
	ticker  *time.Timer
	workers sync.WaitGroup
}

// New constructs an orchestrator reading live config from store.
func New(store *runtime.Store, trk tracker.Tracker, runner agent.Runner, logger *slog.Logger) *Orchestrator {
	if logger == nil {
		logger = slog.Default()
	}
	return &Orchestrator{
		store:   store,
		tracker: trk,
		runner:  runner,
		logger:  logger,
		now:     time.Now,
		cmds:    make(chan any, 256),
		stopCh:  make(chan struct{}),
		doneCh:  make(chan struct{}),
		state:   newState(),
	}
}

func (o *Orchestrator) settings() *config.Settings { return o.store.Settings() }

// workspaceManager builds a manager for the current workspace root/hooks, or nil
// when no root is configured (cleanup is then skipped).
func (o *Orchestrator) workspaceManager(cfg *config.Settings) *workspace.Manager {
	if cfg.Workspace.Root == "" {
		return nil
	}
	return workspace.New(cfg.Workspace.Root, cfg.Hooks, o.logger)
}

// Start performs startup terminal cleanup, schedules the first tick, and runs
// the loop in the background.
func (o *Orchestrator) Start() {
	o.startupTerminalCleanup(o.settings())
	go o.loop()
	o.enqueue(tickMsg{})
}

// Stop signals the loop to shut down and waits for it to finish.
func (o *Orchestrator) Stop() {
	close(o.stopCh)
	<-o.doneCh
}

func (o *Orchestrator) enqueue(m any) {
	select {
	case o.cmds <- m:
	case <-o.stopCh:
	}
}

func (o *Orchestrator) loop() {
	defer close(o.doneCh)
	for {
		select {
		case <-o.stopCh:
			o.shutdown()
			return
		case m := <-o.cmds:
			o.handle(m)
		}
	}
}

func (o *Orchestrator) handle(m any) {
	switch msg := m.(type) {
	case tickMsg:
		o.tick()
	case retryMsg:
		o.handleRetry(msg.issueID)
	case workerExitMsg:
		o.handleWorkerExit(msg.issueID, msg.err)
	case workerEventMsg:
		o.handleWorkerEvent(msg.issueID, msg.ev)
	case queryMsg:
		msg.fn(o.state)
		close(msg.done)
	}
}

func (o *Orchestrator) shutdown() {
	if o.ticker != nil {
		o.ticker.Stop()
	}
	for _, e := range o.state.running {
		if e.cancel != nil {
			e.cancel()
		}
	}
	for _, r := range o.state.retryAttempts {
		if r.timer != nil {
			r.timer.Stop()
		}
	}
	// Wait for worker goroutines to finish unwinding (client.Stop kills the
	// claude process group, after_run hook runs) so shutdown leaves no orphaned
	// subprocesses. Their exit messages are dropped by enqueue (stopCh closed).
	o.workers.Wait()
}

// tick is the poll-and-dispatch cycle (SPEC sections 8.1, 16.2). It captures the
// current settings once so the whole tick uses a consistent snapshot.
func (o *Orchestrator) tick() {
	cfg := o.settings()
	defer o.scheduleNextTick(cfg)

	o.reconcile(cfg)

	if err := cfg.ValidateDispatch(); err != nil {
		o.logger.Error("dispatch validation failed; skipping dispatch", "error", err.Error())
		return
	}

	issues, err := o.tracker.FetchCandidateIssues()
	if err != nil {
		o.logger.Error("candidate fetch failed; skipping dispatch", "error", err.Error())
		return
	}

	sortForDispatch(issues)
	for _, issue := range issues {
		if o.state.availableSlots(cfg) <= 0 {
			break
		}
		if isEligible(issue, cfg, o.state) && o.state.stateSlotAvailable(cfg, issue.State) {
			o.dispatch(issue, 0)
		}
	}
}

func (o *Orchestrator) scheduleNextTick(cfg *config.Settings) {
	o.ticker = time.AfterFunc(millis(cfg.Polling.IntervalMS), func() { o.enqueue(tickMsg{}) })
}

// dispatch spawns a worker for one issue (SPEC section 16.4).
func (o *Orchestrator) dispatch(issue tracker.Issue, attempt int) {
	ctx, cancel := context.WithCancel(context.Background())
	o.state.running[issue.ID] = &RunningEntry{
		Identifier:   issue.Identifier,
		Issue:        issue,
		StartedAt:    o.now(),
		RetryAttempt: attempt,
		cancel:       cancel,
	}
	o.state.claimed[issue.ID] = true
	delete(o.state.retryAttempts, issue.ID)

	var attemptPtr *int
	if attempt > 0 {
		a := attempt
		attemptPtr = &a
	}

	o.workers.Add(1)
	go func() {
		defer o.workers.Done()
		emit := func(ev claude.Event) { o.enqueue(workerEventMsg{issue.ID, ev}) }
		err := o.runner.Run(ctx, issue, attemptPtr, emit)
		o.enqueue(workerExitMsg{issue.ID, err})
	}()
}

// handleWorkerEvent folds one session event into the running entry (SPEC
// sections 10.4, 13.5). Token totals accumulate only from turn_completed.
func (o *Orchestrator) handleWorkerEvent(id string, ev claude.Event) {
	entry := o.state.running[id]
	if entry == nil {
		return
	}
	entry.LastEvent = ev.Kind
	if ev.Message != "" {
		entry.LastMessage = ev.Message
	}
	entry.LastEventAt = ev.Timestamp
	if ev.SessionID != "" {
		entry.SessionID = ev.SessionID
	}

	switch ev.Kind {
	case claude.KindTurnCompleted:
		entry.TurnCount++
		if ev.Usage != nil {
			entry.Input += ev.Usage.Input
			entry.Output += ev.Usage.Output
			entry.Total += ev.Usage.Total
			o.state.tokenTotals.Input += ev.Usage.Input
			o.state.tokenTotals.Output += ev.Usage.Output
			o.state.tokenTotals.Total += ev.Usage.Total
		}
	case claude.KindRateLimit:
		o.state.rateLimits = ev.RateLimit
	}
}

// handleWorkerExit reconciles a worker exit (SPEC section 16.6). Termination
// paths (terminal/non-active/stall) pre-remove the running entry, so an exit
// with no running entry is already handled and ignored here.
func (o *Orchestrator) handleWorkerExit(id string, err error) {
	entry := o.state.running[id]
	if entry == nil {
		return
	}
	delete(o.state.running, id)
	o.addRuntimeSeconds(entry)

	if err == nil {
		o.state.completed[id] = true
		o.scheduleRetry(id, entry.Identifier, 1, continuationDelay, "")
		o.logger.Info("worker completed; scheduling continuation",
			"issue_id", id, "issue_identifier", entry.Identifier)
		return
	}
	attempt := entry.RetryAttempt + 1
	o.scheduleRetry(id, entry.Identifier, attempt, o.failureBackoff(o.settings(), attempt),
		fmt.Sprintf("worker exited: %v", err))
	o.logger.Warn("worker failed; scheduling retry",
		"issue_id", id, "issue_identifier", entry.Identifier, "attempt", attempt, "error", err.Error())
}

// handleRetry re-evaluates a due retry (SPEC sections 8.4, 16.6).
func (o *Orchestrator) handleRetry(id string) {
	entry := o.state.retryAttempts[id]
	if entry == nil {
		return
	}
	delete(o.state.retryAttempts, id)
	if entry.timer != nil {
		entry.timer.Stop()
	}
	cfg := o.settings()

	candidates, err := o.tracker.FetchCandidateIssues()
	if err != nil {
		o.scheduleRetry(id, entry.Identifier, entry.Attempt+1, o.failureBackoff(cfg, entry.Attempt+1), "retry poll failed")
		return
	}

	issue, found := findByID(candidates, id)
	if !found {
		delete(o.state.claimed, id) // released: no longer a candidate
		return
	}
	if !issue.HasAllLabels(cfg.Tracker.RequiredLabels) ||
		(tracker.NormalizeState(issue.State) == "todo" && hasNonTerminalBlocker(issue, cfg)) {
		delete(o.state.claimed, id)
		return
	}
	if o.state.availableSlots(cfg) <= 0 || !o.state.stateSlotAvailable(cfg, issue.State) {
		o.scheduleRetry(id, entry.Identifier, entry.Attempt+1, o.failureBackoff(cfg, entry.Attempt+1), "no available orchestrator slots")
		return
	}
	o.dispatch(issue, entry.Attempt)
}

// reconcile stops ineligible runs before dispatch (SPEC sections 8.5, 16.3).
func (o *Orchestrator) reconcile(cfg *config.Settings) {
	o.reconcileStalled(cfg)

	ids := make([]string, 0, len(o.state.running))
	for id := range o.state.running {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}

	refreshed, err := o.tracker.FetchIssueStatesByIDs(ids)
	if err != nil {
		o.logger.Debug("state refresh failed; keeping workers running", "error", err.Error())
		return
	}

	for _, issue := range refreshed {
		entry := o.state.running[issue.ID]
		if entry == nil {
			continue
		}
		switch {
		case tracker.StateIn(issue.State, cfg.Tracker.TerminalStates):
			o.terminate(cfg, issue.ID, true)
		case tracker.StateIn(issue.State, cfg.Tracker.ActiveStates):
			if !issue.HasAllLabels(cfg.Tracker.RequiredLabels) {
				o.terminate(cfg, issue.ID, false) // required label removed (SPEC 11.2)
				continue
			}
			entry.Issue.State = issue.State
			entry.Issue.Labels = issue.Labels
		default:
			o.terminate(cfg, issue.ID, false) // neither active nor terminal
		}
	}
}

// reconcileStalled kills sessions with no recent activity (SPEC section 8.5 A).
func (o *Orchestrator) reconcileStalled(cfg *config.Settings) {
	if cfg.Claude.StallTimeoutMS <= 0 {
		return
	}
	limit := millis(cfg.Claude.StallTimeoutMS)
	for id, entry := range o.state.running {
		mark := entry.LastEventAt
		if mark.IsZero() {
			mark = entry.StartedAt
		}
		if o.now().Sub(mark) <= limit {
			continue
		}
		identifier, attempt := entry.Identifier, entry.RetryAttempt+1
		entry.cancel()
		delete(o.state.running, id)
		o.addRuntimeSeconds(entry)
		o.scheduleRetry(id, identifier, attempt, o.failureBackoff(cfg, attempt), "stalled")
		o.logger.Warn("worker stalled; scheduling retry", "issue_id", id, "issue_identifier", identifier)
	}
}

// terminate stops a running worker and releases its claim, optionally cleaning
// the workspace. No retry is scheduled (SPEC section 16.3).
func (o *Orchestrator) terminate(cfg *config.Settings, id string, cleanup bool) {
	entry := o.state.running[id]
	if entry == nil {
		return
	}
	entry.cancel()
	delete(o.state.running, id)
	o.addRuntimeSeconds(entry)
	if cleanup {
		if mgr := o.workspaceManager(cfg); mgr != nil {
			if err := mgr.Remove(entry.Identifier); err != nil {
				o.logger.Warn("workspace cleanup failed", "issue_identifier", entry.Identifier, "error", err.Error())
			}
		}
	}
	delete(o.state.claimed, id)
}

func (o *Orchestrator) scheduleRetry(id, identifier string, attempt int, delay time.Duration, errStr string) {
	if old := o.state.retryAttempts[id]; old != nil && old.timer != nil {
		old.timer.Stop()
	}
	re := &RetryEntry{Identifier: identifier, Attempt: attempt, DueAt: o.now().Add(delay), Err: errStr}
	re.timer = time.AfterFunc(delay, func() { o.enqueue(retryMsg{id}) })
	o.state.retryAttempts[id] = re
	o.state.claimed[id] = true
}

// failureBackoff is delay = min(10000 * 2^(attempt-1), max) (SPEC section 8.4).
func (o *Orchestrator) failureBackoff(cfg *config.Settings, attempt int) time.Duration {
	capMS := cfg.Agent.MaxRetryBackoffMS
	if attempt < 1 {
		attempt = 1
	}
	ms := 10000 * (1 << uint(min(attempt-1, 31)))
	if ms <= 0 || ms > capMS {
		ms = capMS
	}
	return millis(ms)
}

func (o *Orchestrator) addRuntimeSeconds(entry *RunningEntry) {
	o.state.tokenTotals.SecondsRunning += o.now().Sub(entry.StartedAt).Seconds()
}

func (o *Orchestrator) startupTerminalCleanup(cfg *config.Settings) {
	mgr := o.workspaceManager(cfg)
	if mgr == nil {
		return
	}
	issues, err := o.tracker.FetchIssuesByStates(cfg.Tracker.TerminalStates)
	if err != nil {
		o.logger.Warn("startup terminal cleanup fetch failed", "error", err.Error())
		return
	}
	for _, issue := range issues {
		if err := mgr.Remove(issue.Identifier); err != nil {
			o.logger.Warn("startup workspace cleanup failed", "issue_identifier", issue.Identifier, "error", err.Error())
		}
	}
}

func findByID(issues []tracker.Issue, id string) (tracker.Issue, bool) {
	for _, i := range issues {
		if i.ID == id {
			return i, true
		}
	}
	return tracker.Issue{}, false
}

func millis(ms int) time.Duration { return time.Duration(ms) * time.Millisecond }
