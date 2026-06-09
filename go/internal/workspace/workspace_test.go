package workspace

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"symphony/go/internal/config"
)

type recorder struct {
	calls []string         // scripts, in call order
	fail  map[string]error // script -> error to return
}

func (r *recorder) run(script, dir string, _ time.Duration) (string, error) {
	r.calls = append(r.calls, script)
	if err := r.fail[script]; err != nil {
		return "failure-output", err
	}
	return "ok", nil
}

func (r *recorder) called(script string) int {
	n := 0
	for _, c := range r.calls {
		if c == script {
			n++
		}
	}
	return n
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestManager(t *testing.T, hooks config.Hooks) (*Manager, *recorder) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "ws")
	rec := &recorder{fail: map[string]error{}}
	m := New(root, hooks, discardLogger())
	m.run = rec.run
	return m, rec
}

var testHooks = config.Hooks{
	AfterCreate:  "AC",
	BeforeRun:    "BR",
	AfterRun:     "AR",
	BeforeRemove: "BRM",
	TimeoutMS:    1000,
}

func TestCreateForIssueCreatesAndReuses(t *testing.T) {
	m, rec := newTestManager(t, testHooks)

	ws, err := m.CreateForIssue("MT-1")
	if err != nil {
		t.Fatal(err)
	}
	if !ws.CreatedNow {
		t.Error("first create should set CreatedNow")
	}
	if info, err := os.Stat(ws.Path); err != nil || !info.IsDir() {
		t.Fatalf("workspace dir missing: %v", err)
	}
	if rec.called("AC") != 1 {
		t.Errorf("after_create called %d times", rec.called("AC"))
	}

	ws2, err := m.CreateForIssue("MT-1")
	if err != nil {
		t.Fatal(err)
	}
	if ws2.CreatedNow {
		t.Error("reuse should not set CreatedNow")
	}
	if rec.called("AC") != 1 {
		t.Errorf("after_create ran again on reuse: %d", rec.called("AC"))
	}
}

func TestAfterCreateFatalRemovesDir(t *testing.T) {
	m, rec := newTestManager(t, testHooks)
	rec.fail["AC"] = errors.New("boom")

	ws, err := m.CreateForIssue("MT-2")
	if err == nil {
		t.Fatal("expected after_create failure to be fatal")
	}
	if ws != nil {
		t.Errorf("expected nil workspace, got %+v", ws)
	}
	path, _ := WorkspacePath(m.root, "MT-2")
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("workspace dir should have been removed, stat err = %v", statErr)
	}
}

func TestBeforeRunFatal(t *testing.T) {
	m, rec := newTestManager(t, testHooks)
	ws, err := m.CreateForIssue("MT-3")
	if err != nil {
		t.Fatal(err)
	}
	rec.fail["BR"] = errors.New("nope")
	if err := m.BeforeRun(ws); err == nil {
		t.Fatal("expected before_run failure to be fatal")
	}
}

func TestAfterRunIgnoresFailure(t *testing.T) {
	m, rec := newTestManager(t, testHooks)
	ws, err := m.CreateForIssue("MT-4")
	if err != nil {
		t.Fatal(err)
	}
	rec.fail["AR"] = errors.New("ignored")
	m.AfterRun(ws) // must not panic or surface error
	if rec.called("AR") != 1 {
		t.Errorf("after_run not called")
	}
}

func TestRemoveRunsBeforeRemoveAndDeletes(t *testing.T) {
	m, rec := newTestManager(t, testHooks)
	ws, err := m.CreateForIssue("MT-5")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove("MT-5"); err != nil {
		t.Fatal(err)
	}
	if rec.called("BRM") != 1 {
		t.Errorf("before_remove called %d times", rec.called("BRM"))
	}
	if _, statErr := os.Stat(ws.Path); !os.IsNotExist(statErr) {
		t.Errorf("workspace not removed, stat err = %v", statErr)
	}
}

func TestRemoveSkipsBeforeRemoveWhenAbsent(t *testing.T) {
	m, rec := newTestManager(t, testHooks)
	if err := m.Remove("never-created"); err != nil {
		t.Fatal(err)
	}
	if rec.called("BRM") != 0 {
		t.Errorf("before_remove should not run when dir is absent")
	}
}

func TestExistingNonDirectoryFails(t *testing.T) {
	m, _ := newTestManager(t, config.Hooks{TimeoutMS: 1000})
	if err := os.MkdirAll(m.root, 0o755); err != nil {
		t.Fatal(err)
	}
	path, _ := WorkspacePath(m.root, "MT-6")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateForIssue("MT-6"); err == nil {
		t.Fatal("expected error when workspace path is a file")
	}
}

func TestEmptyHooksAreNoOps(t *testing.T) {
	m, rec := newTestManager(t, config.Hooks{TimeoutMS: 1000})
	ws, err := m.CreateForIssue("MT-7")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.BeforeRun(ws); err != nil {
		t.Fatal(err)
	}
	m.AfterRun(ws)
	if len(rec.calls) != 0 {
		t.Errorf("no hooks configured but runner was called: %v", rec.calls)
	}
}

func TestCreateForIssueRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	// Plant a symlink at the per-issue workspace path pointing outside the root.
	if err := os.Symlink(outside, filepath.Join(root, "MT-9")); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}

	m := New(root, config.Hooks{TimeoutMS: 1000}, discardLogger())
	if _, err := m.CreateForIssue("MT-9"); !errors.Is(err, ErrUnsafePath) {
		t.Fatalf("symlink escape not rejected: %v", err)
	}
}

func TestRunScriptKillsProcessGroupOnTimeout(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "sentinel")
	// A background child would touch the sentinel after 0.5s; the parent blocks
	// past the 150ms timeout. If only bash were killed, the child would survive
	// and create the sentinel.
	script := fmt.Sprintf("(sleep 0.5; touch %q) & sleep 10", sentinel)
	if _, err := runScript(script, dir, 150*time.Millisecond); !errors.Is(err, ErrHookTimeout) {
		t.Fatalf("expected timeout, got %v", err)
	}
	time.Sleep(time.Second) // well past the child's 0.5s mark
	if _, statErr := os.Stat(sentinel); statErr == nil {
		t.Fatal("background child survived timeout: process group was not killed")
	}
}

// Exercise the real bash-backed runScript for exit and timeout behavior.

func TestRunScriptExitError(t *testing.T) {
	if _, err := runScript("exit 3", t.TempDir(), time.Second); err == nil {
		t.Fatal("expected non-zero exit error")
	}
}

func TestRunScriptTimeout(t *testing.T) {
	_, err := runScript("sleep 5", t.TempDir(), 100*time.Millisecond)
	if !errors.Is(err, ErrHookTimeout) {
		t.Fatalf("expected ErrHookTimeout, got %v", err)
	}
}

func TestRunScriptCwdAndOutput(t *testing.T) {
	dir := t.TempDir()
	out, err := runScript("pwd", dir, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// macOS may symlink TempDir; compare resolved suffix loosely.
	if !strings.Contains(out, filepath.Base(dir)) {
		t.Errorf("hook cwd output = %q, want to contain %q", out, filepath.Base(dir))
	}
}
