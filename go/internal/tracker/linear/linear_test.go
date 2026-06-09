package linear

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"symphony/go/internal/config"
)

type mockResp struct {
	status int
	body   string
	err    error
}

type mockTransport struct {
	responses []mockResp
	requests  []*http.Request
	bodies    []string
	i         int
}

func (m *mockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	m.requests = append(m.requests, req)
	m.bodies = append(m.bodies, string(body))
	if m.i >= len(m.responses) {
		return nil, fmt.Errorf("mock: no response for request %d", m.i)
	}
	r := m.responses[m.i]
	m.i++
	if r.err != nil {
		return nil, r.err
	}
	return &http.Response{
		StatusCode: r.status,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
	}, nil
}

func newAdapter(t *testing.T, m *mockTransport) *Adapter {
	t.Helper()
	cfg := config.Tracker{Endpoint: "http://linear.test", APIKey: "key-123", ProjectSlug: "proj", ActiveStates: []string{"Todo"}}
	a, err := NewAdapter(cfg, nil, &http.Client{Transport: m})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func page(nodes string, hasNext bool, cursor string) string {
	cur := "null"
	if cursor != "" {
		cur = `"` + cursor + `"`
	}
	return fmt.Sprintf(`{"data":{"issues":{"nodes":[%s],"pageInfo":{"hasNextPage":%t,"endCursor":%s}}}}`, nodes, hasNext, cur)
}

func TestNewAdapterValidation(t *testing.T) {
	if _, err := NewAdapter(config.Tracker{ProjectSlug: "p"}, nil, nil); err == nil {
		t.Error("expected missing api key error")
	}
	if _, err := NewAdapter(config.Tracker{APIKey: "k"}, nil, nil); err == nil {
		t.Error("expected missing project slug error")
	}
}

func TestFetchCandidateNormalization(t *testing.T) {
	node := `{"id":"1","identifier":"MT-1","title":"t","description":"d","priority":2,"url":"u","branchName":"b",
	  "createdAt":"2026-02-24T20:10:12Z","state":{"name":"Todo"},
	  "labels":{"nodes":[{"name":"Symphony"},{"name":"Bug"}]},
	  "inverseRelations":{"nodes":[
	    {"type":"blocks","issue":{"id":"9","identifier":"MT-9","state":{"name":"Done"}}},
	    {"type":"duplicate","issue":{"id":"8","identifier":"MT-8"}}]}}`
	m := &mockTransport{responses: []mockResp{{status: 200, body: page(node, false, "")}}}
	a := newAdapter(t, m)

	issues, err := a.FetchCandidateIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 {
		t.Fatalf("got %d issues", len(issues))
	}
	got := issues[0]
	if got.ID != "1" || got.Identifier != "MT-1" || got.State != "Todo" {
		t.Errorf("core fields = %+v", got)
	}
	if got.Priority == nil || *got.Priority != 2 {
		t.Errorf("priority = %v", got.Priority)
	}
	if len(got.Labels) != 2 || got.Labels[0] != "symphony" || got.Labels[1] != "bug" {
		t.Errorf("labels = %v", got.Labels)
	}
	if len(got.BlockedBy) != 1 || got.BlockedBy[0].Identifier != "MT-9" || got.BlockedBy[0].State != "Done" {
		t.Errorf("blockers = %+v (duplicate relation should be filtered)", got.BlockedBy)
	}
	if got.CreatedAt == nil || got.CreatedAt.Year() != 2026 {
		t.Errorf("created_at = %v", got.CreatedAt)
	}

	// Auth header carries the raw token.
	if auth := m.requests[0].Header.Get("Authorization"); auth != "key-123" {
		t.Errorf("authorization header = %q", auth)
	}
}

func TestPriorityZeroBecomesNil(t *testing.T) {
	node := `{"id":"1","identifier":"MT-1","title":"t","priority":0,"state":{"name":"Todo"},
	  "labels":{"nodes":[]},"inverseRelations":{"nodes":[]}}`
	m := &mockTransport{responses: []mockResp{{status: 200, body: page(node, false, "")}}}
	a := newAdapter(t, m)
	issues, err := a.FetchCandidateIssues()
	if err != nil {
		t.Fatal(err)
	}
	if issues[0].Priority != nil {
		t.Errorf("priority 0 should be nil, got %v", *issues[0].Priority)
	}
}

func TestPaginationPreservesOrder(t *testing.T) {
	n1 := `{"id":"1","identifier":"MT-1","title":"t","state":{"name":"Todo"},"labels":{"nodes":[]},"inverseRelations":{"nodes":[]}}`
	n2 := `{"id":"2","identifier":"MT-2","title":"t","state":{"name":"Todo"},"labels":{"nodes":[]},"inverseRelations":{"nodes":[]}}`
	m := &mockTransport{responses: []mockResp{
		{status: 200, body: page(n1, true, "cursor-1")},
		{status: 200, body: page(n2, false, "")},
	}}
	a := newAdapter(t, m)

	issues, err := a.FetchCandidateIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].ID != "1" || issues[1].ID != "2" {
		t.Fatalf("order = %+v", issues)
	}
	if len(m.requests) != 2 {
		t.Fatalf("expected 2 page requests, got %d", len(m.requests))
	}
}

func TestPaginationMissingCursor(t *testing.T) {
	n1 := `{"id":"1","identifier":"MT-1","title":"t","state":{"name":"Todo"},"labels":{"nodes":[]},"inverseRelations":{"nodes":[]}}`
	m := &mockTransport{responses: []mockResp{{status: 200, body: page(n1, true, "")}}} // hasNextPage but null cursor
	a := newAdapter(t, m)
	if _, err := a.FetchCandidateIssues(); !errors.Is(err, ErrMissingCursor) {
		t.Fatalf("expected ErrMissingCursor, got %v", err)
	}
}

func TestGraphQLErrors(t *testing.T) {
	m := &mockTransport{responses: []mockResp{{status: 200, body: `{"errors":[{"message":"bad query"}]}`}}}
	a := newAdapter(t, m)
	if _, err := a.FetchCandidateIssues(); !errors.Is(err, ErrGraphQLErrors) {
		t.Fatalf("expected ErrGraphQLErrors, got %v", err)
	}
}

func TestNon200Status(t *testing.T) {
	m := &mockTransport{responses: []mockResp{{status: 500, body: "boom"}}}
	a := newAdapter(t, m)
	if _, err := a.FetchCandidateIssues(); !errors.Is(err, ErrAPIStatus) {
		t.Fatalf("expected ErrAPIStatus, got %v", err)
	}
}

func TestTransportError(t *testing.T) {
	m := &mockTransport{responses: []mockResp{{err: fmt.Errorf("dial fail")}}}
	a := newAdapter(t, m)
	if _, err := a.FetchCandidateIssues(); !errors.Is(err, ErrAPIRequest) {
		t.Fatalf("expected ErrAPIRequest, got %v", err)
	}
}

func TestEmptyInputsNoCall(t *testing.T) {
	m := &mockTransport{}
	a := newAdapter(t, m)

	if got, err := a.FetchIssuesByStates(nil); err != nil || got != nil {
		t.Errorf("FetchIssuesByStates(nil) = %v, %v", got, err)
	}
	if got, err := a.FetchIssueStatesByIDs(nil); err != nil || got != nil {
		t.Errorf("FetchIssueStatesByIDs(nil) = %v, %v", got, err)
	}
	if len(m.requests) != 0 {
		t.Errorf("expected no API calls, got %d", len(m.requests))
	}
}

func TestFetchIssueStatesByIDsUsesIDFilter(t *testing.T) {
	n1 := `{"id":"1","identifier":"MT-1","state":{"name":"In Progress"},"labels":{"nodes":[{"name":"X"}]}}`
	m := &mockTransport{responses: []mockResp{{status: 200, body: page(n1, false, "")}}}
	a := newAdapter(t, m)

	issues, err := a.FetchIssueStatesByIDs([]string{"1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 1 || issues[0].State != "In Progress" || issues[0].Labels[0] != "x" {
		t.Fatalf("issues = %+v", issues)
	}
	if !strings.Contains(m.bodies[0], `[ID!]`) {
		t.Errorf("query should declare $ids: [ID!]; body = %s", m.bodies[0])
	}
}
