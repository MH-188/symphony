// Command symphony is the CLI entrypoint for the Claude-based Symphony
// orchestrator. Usage: symphony [path-to-WORKFLOW.md] [--port N] [--logs-root DIR].
// When no workflow path is given it defaults to ./WORKFLOW.md (SPEC section 17.7).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"symphony/go/internal/agent"
	"symphony/go/internal/httpserver"
	"symphony/go/internal/orchestrator"
	"symphony/go/internal/runtime"
	"symphony/go/internal/tracker"
	"symphony/go/internal/tracker/linear"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "symphony: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("symphony", flag.ContinueOnError)
	port := fs.Int("port", 0, "enable HTTP dashboard/API on this port (0 = disabled)")
	_ = fs.String("logs-root", "./log", "directory for log output (currently logs go to stderr)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	workflowPath := "./WORKFLOW.md"
	if fs.NArg() > 0 {
		workflowPath = fs.Arg(0)
	}
	absPath, err := filepath.Abs(workflowPath)
	if err != nil {
		return fmt.Errorf("resolve workflow path: %w", err)
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// A bad workflow at startup prevents boot (SPEC section 6.2).
	store, err := runtime.Load(absPath, logger)
	if err != nil {
		return err
	}
	settings := store.Settings()
	if *port != 0 {
		settings.Server.Port = *port
		settings.Server.HasPort = true
	}

	trk, err := buildTracker(store)
	if err != nil {
		return err
	}

	runner := &agent.AgentRunner{Store: store, Tracker: trk, Logger: logger}
	orch := orchestrator.New(store, trk, runner, logger)

	// Hot-reload WORKFLOW.md changes for the lifetime of the process.
	ctx, cancelWatch := context.WithCancel(context.Background())
	defer cancelWatch()
	go store.Watch(ctx)

	logger.Info("symphony starting",
		"workflow", absPath,
		"tracker", settings.Tracker.Kind,
		"project", settings.Tracker.ProjectSlug,
		"workspace_root", settings.Workspace.Root,
		"poll_interval_ms", settings.Polling.IntervalMS)

	orch.Start()

	// OPTIONAL HTTP observability extension, bound to loopback (SPEC section 13.7).
	var httpSrv *httpserver.Server
	if settings.Server.HasPort {
		httpSrv, err = httpserver.New("127.0.0.1", settings.Server.Port, orch, logger)
		if err != nil {
			orch.Stop()
			return err
		}
		go func() {
			if serveErr := httpSrv.Serve(); serveErr != nil {
				logger.Error("http server error", "error", serveErr.Error())
			}
		}()
		logger.Info("http server listening", "addr", httpSrv.Addr())
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig

	logger.Info("symphony shutting down")
	if httpSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = httpSrv.Shutdown(shutdownCtx)
		cancel()
	}
	cancelWatch()
	orch.Stop()
	return nil
}

func buildTracker(store *runtime.Store) (tracker.Tracker, error) {
	cfg := store.Settings().Tracker
	switch cfg.Kind {
	case "linear":
		// Active states are read live so a WORKFLOW.md reload updates the filter.
		return linear.NewAdapter(cfg, func() []string {
			return store.Settings().Tracker.ActiveStates
		}, nil)
	default:
		return nil, fmt.Errorf("unsupported_tracker_kind: %s", cfg.Kind)
	}
}
