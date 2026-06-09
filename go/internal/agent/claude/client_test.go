package claude

import (
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// Fake claude scripts: emit stream-json lines, driven by `bash -lc <Command>`.

const successScript = `echo '{"type":"system","subtype":"init","session_id":"thread-xyz","tools":[]}'
while IFS= read -r line; do
  echo '{"type":"assistant","message":{"id":"msg-1","content":[{"type":"text","text":"working"}],"usage":{"input_tokens":10,"output_tokens":5}},"session_id":"thread-xyz","uuid":"a1"}'
  echo '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"thread-xyz","uuid":"turn-1","usage":{"input_tokens":12,"output_tokens":6}}'
done`

const failScript = `echo '{"type":"system","subtype":"init","session_id":"t","tools":[]}'
while IFS= read -r line; do
  echo '{"type":"result","subtype":"error_during_execution","is_error":true,"session_id":"t","uuid":"turn-1"}'
done`

const stallTurnScript = `echo '{"type":"system","subtype":"init","session_id":"t","tools":[]}'
while IFS= read -r line; do sleep 10; done`

const initTimeoutScript = `sleep 1
echo '{"type":"system","subtype":"init","session_id":"t","tools":[]}'
while IFS= read -r line; do :; done`

const exitAfterInitScript = `echo '{"type":"system","subtype":"init","session_id":"t","tools":[]}'`

type collector struct {
	mu     sync.Mutex
	events []Event
}

func (c *collector) on(e Event) {
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
}

func (c *collector) kinds() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, len(c.events))
	for i, e := range c.events {
		out[i] = e.Kind
	}
	return out
}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func startFake(t *testing.T, script string, read, turn time.Duration) (*Client, *collector) {
	t.Helper()
	col := &collector{}
	c, err := Start(Options{
		Command:       script,
		WorkspacePath: t.TempDir(),
		ReadTimeout:   read,
		TurnTimeout:   turn,
		Logger:        discardLogger(),
		OnEvent:       col.on,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return c, col
}

func TestStartAndRunTurn(t *testing.T) {
	c, col := startFake(t, successScript, 2*time.Second, 2*time.Second)
	defer c.Stop()

	if c.ThreadID() != "thread-xyz" {
		t.Fatalf("threadID = %q", c.ThreadID())
	}
	if err := c.RunTurn("do the work"); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}

	kinds := col.kinds()
	if len(kinds) == 0 || kinds[0] != KindSessionStarted {
		t.Fatalf("first event = %v", kinds)
	}
	var completed *Event
	col.mu.Lock()
	for i := range col.events {
		if col.events[i].Kind == KindTurnCompleted {
			completed = &col.events[i]
		}
	}
	col.mu.Unlock()
	if completed == nil {
		t.Fatalf("no turn_completed event in %v", kinds)
	}
	if completed.Usage == nil || completed.Usage.Input != 12 || completed.Usage.Output != 6 || completed.Usage.Total != 18 {
		t.Fatalf("usage = %+v", completed.Usage)
	}
	if completed.SessionID != "thread-xyz-turn-1" {
		t.Fatalf("session id = %q", completed.SessionID)
	}
}

func TestContinuationTurns(t *testing.T) {
	c, _ := startFake(t, successScript, 2*time.Second, 2*time.Second)
	defer c.Stop()
	for i := 0; i < 3; i++ {
		if err := c.RunTurn("continue"); err != nil {
			t.Fatalf("turn %d: %v", i, err)
		}
	}
}

func TestTurnFailedResult(t *testing.T) {
	c, _ := startFake(t, failScript, 2*time.Second, 2*time.Second)
	defer c.Stop()
	if err := c.RunTurn("x"); !errors.Is(err, ErrTurnFailed) {
		t.Fatalf("expected ErrTurnFailed, got %v", err)
	}
}

func TestTurnTimeout(t *testing.T) {
	c, _ := startFake(t, stallTurnScript, 2*time.Second, 200*time.Millisecond)
	defer c.Stop()
	if err := c.RunTurn("x"); !errors.Is(err, ErrTurnTimeout) {
		t.Fatalf("expected ErrTurnTimeout, got %v", err)
	}
}

func TestInitTimeout(t *testing.T) {
	col := &collector{}
	_, err := Start(Options{
		Command:       initTimeoutScript,
		WorkspacePath: t.TempDir(),
		ReadTimeout:   150 * time.Millisecond,
		TurnTimeout:   2 * time.Second,
		Logger:        discardLogger(),
		OnEvent:       col.on,
	})
	if !errors.Is(err, ErrResponseTimeout) {
		t.Fatalf("expected ErrResponseTimeout, got %v", err)
	}
}

func TestPortExitMidTurn(t *testing.T) {
	c, _ := startFake(t, exitAfterInitScript, 2*time.Second, 2*time.Second)
	defer c.Stop()
	if err := c.RunTurn("x"); !errors.Is(err, ErrPortExit) {
		t.Fatalf("expected ErrPortExit, got %v", err)
	}
}

func TestInvalidWorkspaceCWD(t *testing.T) {
	for _, ws := range []string{"", "relative/path"} {
		_, err := Start(Options{Command: successScript, WorkspacePath: ws, ReadTimeout: time.Second, TurnTimeout: time.Second})
		if !errors.Is(err, ErrInvalidWorkspaceCWD) {
			t.Errorf("ws=%q: expected ErrInvalidWorkspaceCWD, got %v", ws, err)
		}
	}
}
