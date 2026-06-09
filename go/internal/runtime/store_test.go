package runtime

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const validWorkflow = `---
tracker:
  kind: linear
  api_key: k
  project_slug: p
polling:
  interval_ms: %d
---
Work on {{ issue.identifier }}`

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func writeWorkflow(t *testing.T, dir string, intervalMS int) string {
	t.Helper()
	path := filepath.Join(dir, "WORKFLOW.md")
	content := []byte(fmt.Sprintf(validWorkflow, intervalMS))
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadValid(t *testing.T) {
	path := writeWorkflow(t, t.TempDir(), 30000)
	store, err := Load(path, discard())
	if err != nil {
		t.Fatal(err)
	}
	if store.Settings().Polling.IntervalMS != 30000 {
		t.Errorf("interval = %d", store.Settings().Polling.IntervalMS)
	}
	if store.Renderer() == nil {
		t.Error("renderer is nil")
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.md"), discard()); err == nil {
		t.Fatal("expected error for missing file")
	}
}

func TestLoadInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "WORKFLOW.md")
	// Missing tracker kind fails ValidateDispatch.
	os.WriteFile(path, []byte("---\npolling:\n  interval_ms: 1000\n---\nbody"), 0o600)
	if _, err := Load(path, discard()); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestReloadAppliesNewConfig(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, 30000)
	store, err := Load(path, discard())
	if err != nil {
		t.Fatal(err)
	}

	writeWorkflow(t, dir, 5000) // overwrite with new interval
	store.reload()

	if store.Settings().Polling.IntervalMS != 5000 {
		t.Errorf("reload did not apply new interval, got %d", store.Settings().Polling.IntervalMS)
	}
}

func TestReloadKeepsLastGoodOnError(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, 30000)
	store, err := Load(path, discard())
	if err != nil {
		t.Fatal(err)
	}

	// Overwrite with an invalid workflow (missing tracker kind).
	os.WriteFile(path, []byte("---\npolling:\n  interval_ms: 9999\n---\nbody"), 0o600)
	store.reload()

	if store.Settings().Polling.IntervalMS != 30000 {
		t.Errorf("bad reload must keep last good config, got %d", store.Settings().Polling.IntervalMS)
	}
}

func TestWatchHotReload(t *testing.T) {
	dir := t.TempDir()
	path := writeWorkflow(t, dir, 30000)
	store, err := Load(path, discard())
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go store.Watch(ctx)
	time.Sleep(200 * time.Millisecond) // let the watcher register before writing

	writeWorkflow(t, dir, 7000)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if store.Settings().Polling.IntervalMS == 7000 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("watch did not hot-reload; interval still %d", store.Settings().Polling.IntervalMS)
}

func TestNewStaticNoWatch(t *testing.T) {
	store := NewStatic(nil, nil)
	// Watch must be a no-op (empty path) and return immediately.
	done := make(chan struct{})
	go func() { store.Watch(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Watch on static store should return immediately")
	}
}
