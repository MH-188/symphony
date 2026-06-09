// Package httpserver is the OPTIONAL HTTP observability/control extension
// (SPEC section 13.7): a dashboard at /, a JSON API under /api/v1/*, and a
// /refresh trigger. It is read-only except for /refresh and must never be
// required for orchestrator correctness.
package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"symphony/go/internal/orchestrator"
)

// Provider is the orchestrator surface the server reads from.
type Provider interface {
	Snapshot() orchestrator.Snapshot
	IssueDetail(identifier string) (orchestrator.IssueDetail, bool)
	RequestRefresh()
}

// Server wraps an http.Server bound to a listener.
type Server struct {
	provider Provider
	logger   *slog.Logger
	ln       net.Listener
	srv      *http.Server
}

// New binds a listener on host:port (port 0 = ephemeral) and prepares routes.
// Callers SHOULD pass a loopback host unless wider exposure is intended
// (SPEC section 13.7).
func New(host string, port int, provider Provider, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
	if err != nil {
		return nil, fmt.Errorf("http listen: %w", err)
	}
	s := &Server{provider: provider, logger: logger, ln: ln}
	s.srv = &http.Server{Handler: s.routes()}
	return s, nil
}

// Addr is the actual bound address (useful when port 0 was requested).
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Serve blocks serving requests until Shutdown is called.
func (s *Server) Serve() error {
	if err := s.srv.Serve(s.ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// Shutdown gracefully stops the server.
func (s *Server) Shutdown(ctx context.Context) error { return s.srv.Shutdown(ctx) }

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", s.handleDashboard)
	mux.HandleFunc("GET /api/v1/state", s.handleState)
	mux.HandleFunc("POST /api/v1/refresh", s.handleRefresh)
	mux.HandleFunc("GET /api/v1/{identifier}", s.handleIssue)
	return mux
}

func (s *Server) handleState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.provider.Snapshot())
}

func (s *Server) handleIssue(w http.ResponseWriter, r *http.Request) {
	identifier := r.PathValue("identifier")
	detail, ok := s.provider.IssueDetail(identifier)
	if !ok {
		writeError(w, http.StatusNotFound, "issue_not_found", fmt.Sprintf("issue %q not tracked", identifier))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleRefresh(w http.ResponseWriter, _ *http.Request) {
	s.provider.RequestRefresh()
	writeJSON(w, http.StatusAccepted, map[string]any{
		"queued":       true,
		"requested_at": time.Now().UTC(),
		"operations":   []string{"poll", "reconcile"},
	})
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	// "GET /" matches every unmatched path; only serve the root document.
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, "not_found", "no such path")
		return
	}
	snap := s.provider.Snapshot()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, dashboardHTML, snap.Counts.Running, snap.Counts.Retrying,
		snap.Totals.Input, snap.Totals.Output, snap.Totals.Total, snap.Totals.SecondsRunning,
		renderRunningRows(snap), snap.GeneratedAt.Format(time.RFC3339))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{"code": code, "message": message},
	})
}

func renderRunningRows(snap orchestrator.Snapshot) string {
	rows := ""
	for _, r := range snap.Running {
		rows += fmt.Sprintf(
			"<tr><td>%s</td><td>%s</td><td>%d</td><td>%s</td><td>%d</td></tr>",
			r.IssueIdentifier, r.State, r.TurnCount, r.LastEvent, r.Tokens.Total)
	}
	if rows == "" {
		rows = `<tr><td colspan="5">no running sessions</td></tr>`
	}
	return rows
}

const dashboardHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Symphony</title>
<style>body{font-family:system-ui,sans-serif;margin:2rem}table{border-collapse:collapse}td,th{border:1px solid #ccc;padding:4px 8px}</style>
</head><body>
<h1>Symphony</h1>
<p>running: <b>%d</b> &nbsp; retrying: <b>%d</b></p>
<p>tokens — input: %d, output: %d, total: %d &nbsp; runtime: %.1fs</p>
<table><thead><tr><th>issue</th><th>state</th><th>turns</th><th>last event</th><th>tokens</th></tr></thead>
<tbody>%s</tbody></table>
<p style="color:#888">generated %s</p>
</body></html>`
