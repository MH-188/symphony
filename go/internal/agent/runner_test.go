package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"symphony/go/internal/agent/claude"
	"symphony/go/internal/agent/prompt"
	"symphony/go/internal/config"
	"symphony/go/internal/runtime"
	"symphony/go/internal/tracker"
	"symphony/go/internal/tracker/memory"
)

// Fake claude: init, then one assistant+result per input line.
const fakeClaude = `echo '{"type":"system","subtype":"init","session_id":"thr","tools":[]}'
while IFS= read -r line; do
  echo '{"type":"assistant","message":{"id":"m","content":[{"type":"text","text":"working"}]},"session_id":"thr","uuid":"a"}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":"ok","session_id":"thr","uuid":"t","usage":{"input_tokens":3,"output_tokens":2}}'
done`

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type eventSink struct {
	mu     sync.Mutex
	events []claude.Event
}

func (s *eventSink) on(e claude.Event) {
	s.mu.Lock()
	s.events = append(s.events, e)
	s.mu.Unlock()
}

func (s *eventSink) count(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.events {
		if e.Kind == kind {
			n++
		}
	}
	return n
}

func newRunner(t *testing.T, command string, maxTurns int) (*AgentRunner, *memory.Tracker, string) {
	t.Helper()
	mem := memory.New([]string{"Todo"}, []string{"Done"})
	mem.Set(tracker.Issue{ID: "1", Identifier: "MT-1", Title: "Add login", State: "Todo"})

	renderer, err := prompt.New("Work on {{ issue.identifier }}: {{ issue.title }}")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "ws")
	settings := &config.Settings{
		Tracker:   config.Tracker{ActiveStates: []string{"Todo"}},
		Workspace: config.Workspace{Root: root},
		Hooks:     config.Hooks{TimeoutMS: 1000},
		Agent:     config.Agent{MaxTurns: maxTurns},
		Claude:    config.Claude{Command: command, TurnTimeoutMS: 2000, ReadTimeoutMS: 2000},
	}
	store := runtime.NewStatic(settings, renderer)

	return &AgentRunner{Store: store, Tracker: mem, Logger: discardLogger()}, mem, root
}

func TestAgentRunnerMultiTurn(t *testing.T) {
	r, _, root := newRunner(t, fakeClaude, 2)
	sink := &eventSink{}

	issue := tracker.Issue{ID: "1", Identifier: "MT-1", Title: "Add login", State: "Todo"}
	if err := r.Run(context.Background(), issue, nil, sink.on); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if _, err := os.Stat(filepath.Join(root, "MT-1")); err != nil {
		t.Errorf("workspace not created: %v", err)
	}
	if sink.count(claude.KindSessionStarted) != 1 {
		t.Errorf("session_started count = %d", sink.count(claude.KindSessionStarted))
	}
	if got := sink.count(claude.KindTurnCompleted); got != 2 {
		t.Errorf("turn_completed count = %d, want 2", got)
	}
}

func TestAgentRunnerStopsWhenIssueLeavesActive(t *testing.T) {
	r, mem, _ := newRunner(t, fakeClaude, 10)
	mem.SetState("1", "Done") // refresh after turn 1 sees terminal -> stop
	sink := &eventSink{}

	issue := tracker.Issue{ID: "1", Identifier: "MT-1", Title: "t", State: "Todo"}
	if err := r.Run(context.Background(), issue, nil, sink.on); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := sink.count(claude.KindTurnCompleted); got != 1 {
		t.Errorf("turn_completed count = %d, want 1 (stop after issue left active)", got)
	}
}

func TestAgentRunnerStartupFailure(t *testing.T) {
	// Command exits immediately with no init event -> session startup fails.
	r, _, _ := newRunner(t, "exit 0", 2)
	issue := tracker.Issue{ID: "1", Identifier: "MT-1", Title: "t", State: "Todo"}
	err := r.Run(context.Background(), issue, nil, func(claude.Event) {})
	if err == nil {
		t.Fatal("expected startup failure error")
	}
	if !errors.Is(err, claude.ErrStartupFailed) && !errors.Is(err, claude.ErrResponseTimeout) {
		t.Fatalf("unexpected error: %v", err)
	}
}
