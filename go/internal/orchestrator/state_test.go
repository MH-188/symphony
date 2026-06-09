package orchestrator

import (
	"testing"
	"time"

	"symphony/go/internal/config"
	"symphony/go/internal/tracker"
)

func testCfg() *config.Settings {
	return &config.Settings{
		Tracker: config.Tracker{
			Kind: "linear", APIKey: "k", ProjectSlug: "p",
			ActiveStates:   []string{"Todo", "In Progress"},
			TerminalStates: []string{"Done", "Cancelled"},
		},
		Polling: config.Polling{IntervalMS: 3600000},
		Agent: config.Agent{
			MaxConcurrentAgents:  10,
			MaxTurns:             5,
			MaxRetryBackoffMS:    300000,
			MaxConcurrentByState: map[string]int{},
		},
		Claude: config.Claude{Command: "fake", TurnTimeoutMS: 1000, ReadTimeoutMS: 1000, StallTimeoutMS: 300000},
	}
}

func todo(id, ident string) tracker.Issue {
	return tracker.Issue{ID: id, Identifier: ident, Title: "t", State: "Todo"}
}

func TestIsEligible(t *testing.T) {
	cfg := testCfg()
	s := newState()

	if !isEligible(todo("1", "MT-1"), cfg, s) {
		t.Error("plain Todo should be eligible")
	}
	// missing required field
	if isEligible(tracker.Issue{ID: "1", Identifier: "MT-1", State: "Todo"}, cfg, s) {
		t.Error("missing title should be ineligible")
	}
	// terminal state
	if isEligible(tracker.Issue{ID: "1", Identifier: "MT-1", Title: "t", State: "Done"}, cfg, s) {
		t.Error("terminal should be ineligible")
	}
	// non-active
	if isEligible(tracker.Issue{ID: "1", Identifier: "MT-1", Title: "t", State: "Backlog"}, cfg, s) {
		t.Error("non-active should be ineligible")
	}
	// already running
	s.running["1"] = &RunningEntry{}
	if isEligible(todo("1", "MT-1"), cfg, s) {
		t.Error("running should be ineligible")
	}
	delete(s.running, "1")
	// already claimed
	s.claimed["1"] = true
	if isEligible(todo("1", "MT-1"), cfg, s) {
		t.Error("claimed should be ineligible")
	}
}

func TestIsEligibleRequiredLabels(t *testing.T) {
	cfg := testCfg()
	cfg.Tracker.RequiredLabels = []string{"symphony"}
	s := newState()

	withLabel := todo("1", "MT-1")
	withLabel.Labels = []string{"symphony"}
	if !isEligible(withLabel, cfg, s) {
		t.Error("issue with required label should be eligible")
	}
	if isEligible(todo("2", "MT-2"), cfg, s) {
		t.Error("issue missing required label should be ineligible")
	}
}

func TestIsEligibleTodoBlockerRule(t *testing.T) {
	cfg := testCfg()
	s := newState()

	blocked := todo("1", "MT-1")
	blocked.BlockedBy = []tracker.Blocker{{ID: "b", State: "In Progress"}} // non-terminal
	if isEligible(blocked, cfg, s) {
		t.Error("Todo with non-terminal blocker should be ineligible")
	}

	unblocked := todo("2", "MT-2")
	unblocked.BlockedBy = []tracker.Blocker{{ID: "b", State: "Done"}} // terminal
	if !isEligible(unblocked, cfg, s) {
		t.Error("Todo with terminal blocker should be eligible")
	}

	// blocker rule only applies to Todo
	inProgress := tracker.Issue{ID: "3", Identifier: "MT-3", Title: "t", State: "In Progress",
		BlockedBy: []tracker.Blocker{{ID: "b", State: "In Progress"}}}
	if !isEligible(inProgress, cfg, s) {
		t.Error("In Progress with blocker should still be eligible")
	}
}

func TestSortForDispatch(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	p1, p3 := 1, 3
	issues := []tracker.Issue{
		{Identifier: "MT-C", Priority: nil, CreatedAt: &t1},
		{Identifier: "MT-A", Priority: &p3, CreatedAt: &t1},
		{Identifier: "MT-B", Priority: &p1, CreatedAt: &t2},
		{Identifier: "MT-D", Priority: &p1, CreatedAt: &t1},
	}
	sortForDispatch(issues)
	got := []string{issues[0].Identifier, issues[1].Identifier, issues[2].Identifier, issues[3].Identifier}
	want := []string{"MT-D", "MT-B", "MT-A", "MT-C"} // p1 oldest, p1 newer, p3, nil-last
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sort order = %v, want %v", got, want)
		}
	}
}

func TestSlots(t *testing.T) {
	cfg := testCfg()
	cfg.Agent.MaxConcurrentAgents = 2
	s := newState()
	if s.availableSlots(cfg) != 2 {
		t.Errorf("slots = %d", s.availableSlots(cfg))
	}
	s.running["1"] = &RunningEntry{Issue: todo("1", "MT-1")}
	if s.availableSlots(cfg) != 1 {
		t.Errorf("slots after 1 = %d", s.availableSlots(cfg))
	}
}

func TestPerStateSlots(t *testing.T) {
	cfg := testCfg()
	cfg.Agent.MaxConcurrentByState = map[string]int{"todo": 1}
	s := newState()
	if !s.stateSlotAvailable(cfg, "Todo") {
		t.Error("expected a Todo slot free")
	}
	s.running["1"] = &RunningEntry{Issue: todo("1", "MT-1")}
	if s.stateSlotAvailable(cfg, "Todo") {
		t.Error("Todo per-state limit reached, should be unavailable")
	}
	// other states still fall back to global limit
	if !s.stateSlotAvailable(cfg, "In Progress") {
		t.Error("In Progress should use global limit")
	}
}
