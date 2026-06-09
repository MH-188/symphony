package httpserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"symphony/go/internal/orchestrator"
)

type fakeProvider struct {
	refreshed int
}

func (f *fakeProvider) Snapshot() orchestrator.Snapshot {
	return orchestrator.Snapshot{
		Counts:  orchestrator.Counts{Running: 1, Retrying: 2},
		Running: []orchestrator.RunningRow{{IssueIdentifier: "MT-1", State: "In Progress", TurnCount: 3, Tokens: orchestrator.TokenCounts{Total: 50}}},
		Totals:  orchestrator.TokenSnapshot{Input: 10, Output: 20, Total: 30, SecondsRunning: 5},
	}
}

func (f *fakeProvider) IssueDetail(id string) (orchestrator.IssueDetail, bool) {
	if id == "MT-1" {
		return orchestrator.IssueDetail{IssueIdentifier: "MT-1", IssueID: "1", Status: "running"}, true
	}
	return orchestrator.IssueDetail{}, false
}

func (f *fakeProvider) RequestRefresh() { f.refreshed++ }

func testServer(p Provider) http.Handler {
	s := &Server{provider: p, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	return s.routes()
}

func do(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestStateEndpoint(t *testing.T) {
	rec := do(t, testServer(&fakeProvider{}), http.MethodGet, "/api/v1/state")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var snap orchestrator.Snapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Counts.Running != 1 || snap.Counts.Retrying != 2 {
		t.Errorf("counts = %+v", snap.Counts)
	}
	if snap.Totals.Total != 30 {
		t.Errorf("totals = %+v", snap.Totals)
	}
}

func TestIssueEndpointFound(t *testing.T) {
	rec := do(t, testServer(&fakeProvider{}), http.MethodGet, "/api/v1/MT-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var detail orchestrator.IssueDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.IssueIdentifier != "MT-1" || detail.Status != "running" {
		t.Errorf("detail = %+v", detail)
	}
}

func TestIssueEndpointNotFound(t *testing.T) {
	rec := do(t, testServer(&fakeProvider{}), http.MethodGet, "/api/v1/UNKNOWN")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	var env map[string]map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if env["error"]["code"] != "issue_not_found" {
		t.Errorf("error envelope = %v", env)
	}
}

func TestRefreshEndpoint(t *testing.T) {
	fp := &fakeProvider{}
	rec := do(t, testServer(fp), http.MethodPost, "/api/v1/refresh")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d", rec.Code)
	}
	if fp.refreshed != 1 {
		t.Errorf("RequestRefresh called %d times", fp.refreshed)
	}
}

func TestMethodNotAllowed(t *testing.T) {
	rec := do(t, testServer(&fakeProvider{}), http.MethodPost, "/api/v1/state")
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestDashboard(t *testing.T) {
	rec := do(t, testServer(&fakeProvider{}), http.MethodGet, "/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content-type = %q", ct)
	}
	if !strings.Contains(rec.Body.String(), "MT-1") {
		t.Errorf("dashboard should list running issue; body=%s", rec.Body.String())
	}
}
