// Package memory is an in-memory Tracker adapter for tests and local runs
// without tracker credentials (the SPEC section 11 contract, Tracker.Memory
// equivalent). It is safe for concurrent use: the orchestrator polls from its
// own goroutine while tests mutate issue state.
package memory

import (
	"sort"
	"sync"

	"symphony/go/internal/tracker"
)

// Ensure the in-memory adapter satisfies the Tracker boundary at compile time.
var _ tracker.Tracker = (*Tracker)(nil)

// Tracker is the in-memory adapter. Construct with New.
type Tracker struct {
	mu             sync.Mutex
	issues         map[string]tracker.Issue // keyed by Issue.ID, insertion order tracked separately
	order          []string
	activeStates   []string
	terminalStates []string
	err            error
}

// New returns an empty in-memory tracker configured with the given active and
// terminal states (used to answer FetchCandidateIssues).
func New(activeStates, terminalStates []string) *Tracker {
	return &Tracker{
		issues:         map[string]tracker.Issue{},
		activeStates:   append([]string(nil), activeStates...),
		terminalStates: append([]string(nil), terminalStates...),
	}
}

// Set adds or replaces an issue. Labels are normalized on store so the adapter
// behaves like a real backend after normalization (SPEC section 11.3).
func (t *Tracker) Set(issue tracker.Issue) {
	t.mu.Lock()
	defer t.mu.Unlock()
	issue.Labels = tracker.NormalizeLabels(issue.Labels)
	if _, exists := t.issues[issue.ID]; !exists {
		t.order = append(t.order, issue.ID)
	}
	t.issues[issue.ID] = issue
}

// SetState mutates an existing issue's state, simulating tracker-side progress
// or terminal transitions during a run. No-op if the ID is unknown.
func (t *Tracker) SetState(id, state string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if issue, ok := t.issues[id]; ok {
		issue.State = state
		t.issues[id] = issue
	}
}

// Remove deletes an issue, simulating it disappearing from candidate results.
func (t *Tracker) Remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.issues, id)
	for i, oid := range t.order {
		if oid == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
}

// SetError makes the next fetch calls return err (nil clears it). Used to
// exercise orchestrator tracker-failure handling.
func (t *Tracker) SetError(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.err = err
}

// FetchCandidateIssues returns issues whose state is in the configured active
// states, in insertion order.
func (t *Tracker) FetchCandidateIssues() ([]tracker.Issue, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return nil, t.err
	}
	return t.filter(func(i tracker.Issue) bool {
		return tracker.StateIn(i.State, t.activeStates)
	}), nil
}

// FetchIssuesByStates returns issues whose state is in stateNames. An empty
// input returns no issues without scanning (SPEC section 17.3).
func (t *Tracker) FetchIssuesByStates(stateNames []string) ([]tracker.Issue, error) {
	if len(stateNames) == 0 {
		return nil, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return nil, t.err
	}
	return t.filter(func(i tracker.Issue) bool {
		return tracker.StateIn(i.State, stateNames)
	}), nil
}

// FetchIssueStatesByIDs returns issues matching the given IDs.
func (t *Tracker) FetchIssueStatesByIDs(issueIDs []string) ([]tracker.Issue, error) {
	if len(issueIDs) == 0 {
		return nil, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return nil, t.err
	}
	want := make(map[string]struct{}, len(issueIDs))
	for _, id := range issueIDs {
		want[id] = struct{}{}
	}
	return t.filter(func(i tracker.Issue) bool {
		_, ok := want[i.ID]
		return ok
	}), nil
}

// filter returns issues passing keep, in insertion order. Caller holds the lock.
// Each returned issue is deep-copied for its slice fields so consumers cannot
// mutate the adapter's stored state through shared backing arrays.
func (t *Tracker) filter(keep func(tracker.Issue) bool) []tracker.Issue {
	out := make([]tracker.Issue, 0, len(t.order))
	for _, id := range t.order {
		issue, ok := t.issues[id]
		if ok && keep(issue) {
			out = append(out, cloneIssue(issue))
		}
	}
	return out
}

// cloneIssue copies the slice fields so the returned value shares no mutable
// backing arrays with the stored issue. Pointer scalars (Priority, timestamps)
// are treated as immutable and shared.
func cloneIssue(in tracker.Issue) tracker.Issue {
	if in.Labels != nil {
		in.Labels = append([]string(nil), in.Labels...)
	}
	if in.BlockedBy != nil {
		in.BlockedBy = append([]tracker.Blocker(nil), in.BlockedBy...)
	}
	return in
}

// Snapshot returns all stored issues sorted by ID, for test assertions.
func (t *Tracker) Snapshot() []tracker.Issue {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := t.filter(func(tracker.Issue) bool { return true })
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}
