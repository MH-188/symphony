package memory

import (
	"errors"
	"testing"

	"symphony/go/internal/tracker"
)

func newTestTracker() *Tracker {
	t := New([]string{"Todo", "In Progress"}, []string{"Done", "Cancelled"})
	t.Set(tracker.Issue{ID: "1", Identifier: "MT-1", Title: "first", State: "Todo"})
	t.Set(tracker.Issue{ID: "2", Identifier: "MT-2", Title: "second", State: "In Progress"})
	t.Set(tracker.Issue{ID: "3", Identifier: "MT-3", Title: "third", State: "Done"})
	return t
}

func TestFetchCandidateIssuesFiltersActive(t *testing.T) {
	mem := newTestTracker()
	got, err := mem.FetchCandidateIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Fatalf("candidates = %+v", got)
	}
}

func TestFetchIssuesByStatesEmptyNoScan(t *testing.T) {
	mem := newTestTracker()
	mem.SetError(errors.New("should not be called"))
	got, err := mem.FetchIssuesByStates(nil)
	if err != nil {
		t.Fatalf("empty input must not hit backend: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil, got %+v", got)
	}
}

func TestFetchIssuesByStates(t *testing.T) {
	mem := newTestTracker()
	got, err := mem.FetchIssuesByStates([]string{"done"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "3" {
		t.Fatalf("terminal issues = %+v", got)
	}
}

func TestFetchIssueStatesByIDs(t *testing.T) {
	mem := newTestTracker()
	got, err := mem.FetchIssueStatesByIDs([]string{"2", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "2" {
		t.Fatalf("by ids = %+v", got)
	}

	empty, err := mem.FetchIssueStatesByIDs(nil)
	if err != nil || empty != nil {
		t.Fatalf("empty ids: got %+v err %v", empty, err)
	}
}

func TestSetStateAndReconcileView(t *testing.T) {
	mem := newTestTracker()
	mem.SetState("2", "Done")
	got, _ := mem.FetchCandidateIssues()
	if len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("after transition, candidates = %+v", got)
	}
	refreshed, _ := mem.FetchIssueStatesByIDs([]string{"2"})
	if len(refreshed) != 1 || refreshed[0].State != "Done" {
		t.Fatalf("refreshed state = %+v", refreshed)
	}
}

func TestRemove(t *testing.T) {
	mem := newTestTracker()
	mem.Remove("1")
	got, _ := mem.FetchCandidateIssues()
	if len(got) != 1 || got[0].ID != "2" {
		t.Fatalf("after remove, candidates = %+v", got)
	}
}

func TestSetErrorPropagates(t *testing.T) {
	mem := newTestTracker()
	sentinel := errors.New("boom")
	mem.SetError(sentinel)
	if _, err := mem.FetchCandidateIssues(); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	mem.SetError(nil)
	if _, err := mem.FetchCandidateIssues(); err != nil {
		t.Fatalf("error not cleared: %v", err)
	}
}

func TestFetchReturnsIndependentSlices(t *testing.T) {
	mem := New(nil, nil)
	mem.Set(tracker.Issue{
		ID: "x", State: "Todo",
		Labels:    []string{"a", "b"},
		BlockedBy: []tracker.Blocker{{ID: "y"}},
	})

	first := mem.Snapshot()[0]
	// Mutate the returned slices in place; the store must not change.
	first.Labels[0] = "MUTATED"
	first.BlockedBy[0].ID = "MUTATED"

	second := mem.Snapshot()[0]
	if second.Labels[0] != "a" || second.BlockedBy[0].ID != "y" {
		t.Fatalf("stored issue mutated through shared backing array: %+v", second)
	}
}

func TestLabelsNormalizedOnStore(t *testing.T) {
	mem := New(nil, nil)
	mem.Set(tracker.Issue{ID: "x", State: "Todo", Labels: []string{" Symphony ", "BUG"}})
	got := mem.Snapshot()
	if len(got) != 1 || got[0].Labels[0] != "symphony" || got[0].Labels[1] != "bug" {
		t.Fatalf("labels = %+v", got[0].Labels)
	}
}
