package orchestrator

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"symphony/go/internal/agent/claude"
	"symphony/go/internal/runtime"
	"symphony/go/internal/tracker"
	"symphony/go/internal/tracker/memory"
)

// fakeRunner lets tests start and complete worker runs deterministically.
type fakeRunner struct {
	mu          sync.Mutex
	startedCh   chan string
	gates       map[string]chan error
	active      int
	cancelDelay time.Duration // simulated unwind time after ctx cancel
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{startedCh: make(chan string, 64), gates: map[string]chan error{}}
}

func (f *fakeRunner) gate(id string) chan error {
	f.mu.Lock()
	defer f.mu.Unlock()
	ch, ok := f.gates[id]
	if !ok {
		ch = make(chan error, 1)
		f.gates[id] = ch
	}
	return ch
}

func (f *fakeRunner) Run(ctx context.Context, issue tracker.Issue, attempt *int, emit func(claude.Event)) error {
	f.mu.Lock()
	f.active++
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.active--
		f.mu.Unlock()
	}()

	f.startedCh <- issue.ID
	select {
	case err := <-f.gate(issue.ID):
		return err
	case <-ctx.Done():
		if f.cancelDelay > 0 {
			time.Sleep(f.cancelDelay)
		}
		return ctx.Err()
	}
}

func (f *fakeRunner) complete(id string, err error) { f.gate(id) <- err }

func (f *fakeRunner) activeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Test-only synchronous helpers (same package).

func (o *Orchestrator) testPoll() { o.enqueue(tickMsg{}) }

func (o *Orchestrator) read(fn func(*State)) {
	done := make(chan struct{})
	o.enqueue(queryMsg{fn: fn, done: done})
	<-done
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for: %s", msg)
}

func newMem() *memory.Tracker {
	return memory.New([]string{"Todo", "In Progress"}, []string{"Done", "Cancelled"})
}

func TestDispatchAndContinuation(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	if id := <-fr.startedCh; id != "1" {
		t.Fatalf("started %q", id)
	}

	var running, claimed int
	o.read(func(s *State) { running = len(s.running); claimed = len(s.claimed) })
	if running != 1 || claimed != 1 {
		t.Fatalf("running=%d claimed=%d", running, claimed)
	}

	fr.complete("1", nil)

	var hasRetry bool
	waitFor(t, time.Second, func() bool {
		o.read(func(s *State) { _, hasRetry = s.retryAttempts["1"] })
		return hasRetry
	}, "continuation retry scheduled after normal exit")

	o.read(func(s *State) {
		if !s.completed["1"] {
			t.Error("issue not marked completed")
		}
		if s.retryAttempts["1"].Attempt != 1 {
			t.Errorf("continuation attempt = %d, want 1", s.retryAttempts["1"].Attempt)
		}
	})
}

func TestAbnormalExitSchedulesBackoff(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	<-fr.startedCh
	fr.complete("1", errors.New("boom"))

	var attempt int
	var errStr string
	waitFor(t, time.Second, func() bool {
		ok := false
		o.read(func(s *State) {
			if r := s.retryAttempts["1"]; r != nil {
				attempt, errStr, ok = r.Attempt, r.Err, true
			}
		})
		return ok
	}, "backoff retry scheduled after abnormal exit")
	if attempt != 1 || errStr == "" {
		t.Fatalf("attempt=%d err=%q", attempt, errStr)
	}
}

func TestSlotLimitBlocksSecondDispatch(t *testing.T) {
	cfg := testCfg()
	cfg.Agent.MaxConcurrentAgents = 1
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	mem.Set(todo("2", "MT-2"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(cfg, nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	first := <-fr.startedCh
	select {
	case second := <-fr.startedCh:
		t.Fatalf("second dispatch %q should have been blocked by slot limit (first=%q)", second, first)
	case <-time.After(150 * time.Millisecond):
	}

	var running int
	o.read(func(s *State) { running = len(s.running) })
	if running != 1 {
		t.Fatalf("running = %d, want 1", running)
	}
}

func TestReconcileTerminalStopsWorker(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	<-fr.startedCh
	mem.SetState("1", "Done") // becomes terminal
	o.testPoll()              // tick -> reconcile terminates the worker

	waitFor(t, time.Second, func() bool {
		empty := false
		o.read(func(s *State) { empty = len(s.running) == 0 && len(s.claimed) == 0 })
		return empty
	}, "terminal issue worker stopped and claim released")
}

func TestReconcileNonActiveStopsWorker(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	<-fr.startedCh
	mem.SetState("1", "Backlog") // neither active nor terminal
	o.testPoll()

	waitFor(t, time.Second, func() bool {
		empty := false
		o.read(func(s *State) { empty = len(s.running) == 0 && len(s.claimed) == 0 })
		return empty
	}, "non-active issue worker stopped")
}

func TestStallDetection(t *testing.T) {
	cfg := testCfg()
	cfg.Claude.StallTimeoutMS = 50
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(cfg, nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	<-fr.startedCh
	time.Sleep(80 * time.Millisecond) // exceed stall timeout
	o.testPoll()                      // reconcile detects the stall

	waitFor(t, time.Second, func() bool {
		stalled := false
		o.read(func(s *State) {
			_, retrying := s.retryAttempts["1"]
			stalled = len(s.running) == 0 && retrying
		})
		return stalled
	}, "stalled worker killed and retry scheduled")
}

func TestStopWaitsForWorkers(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	fr.cancelDelay = 100 * time.Millisecond // worker takes time to unwind after cancel
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	<-fr.startedCh

	o.Stop() // must block until the worker finishes unwinding

	if n := fr.activeCount(); n != 0 {
		t.Fatalf("Stop returned with %d workers still active", n)
	}
}

func TestRetryReleasesWhenIssueGone(t *testing.T) {
	mem := newMem()
	mem.Set(todo("1", "MT-1"))
	fr := newFakeRunner()
	o := New(runtime.NewStatic(testCfg(), nil), mem, fr, discard())
	o.Start()
	defer o.Stop()

	<-fr.startedCh
	// Normal exit schedules a ~1s continuation retry; remove the issue so the
	// retry finds no candidate and releases the claim.
	fr.complete("1", nil)
	waitFor(t, time.Second, func() bool {
		has := false
		o.read(func(s *State) { _, has = s.retryAttempts["1"] })
		return has
	}, "continuation retry scheduled")
	mem.Remove("1")

	waitFor(t, 3*time.Second, func() bool {
		released := false
		o.read(func(s *State) {
			_, claimed := s.claimed["1"]
			_, retrying := s.retryAttempts["1"]
			released = !claimed && !retrying
		})
		return released
	}, "retry released claim when issue disappeared")
}
