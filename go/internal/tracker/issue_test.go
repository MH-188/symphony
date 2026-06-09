package tracker

import "testing"

func TestStateIn(t *testing.T) {
	set := []string{"Todo", "In Progress"}
	if !StateIn("in progress", set) {
		t.Error("case-insensitive match failed")
	}
	if !StateIn("  Todo ", set) {
		t.Error("whitespace-trimmed match failed")
	}
	if StateIn("Done", set) {
		t.Error("unexpected match")
	}
}

func TestHasAllLabels(t *testing.T) {
	issue := Issue{Labels: NormalizeLabels([]string{"Symphony", "Backend"})}

	if !issue.HasAllLabels([]string{"symphony"}) {
		t.Error("expected single-label match")
	}
	if !issue.HasAllLabels([]string{" SYMPHONY ", "backend"}) {
		t.Error("expected case/whitespace-insensitive match for all labels")
	}
	if issue.HasAllLabels([]string{"symphony", "missing"}) {
		t.Error("must require every label")
	}
	if issue.HasAllLabels([]string{""}) {
		t.Error("blank required label must match no issue")
	}
	if !issue.HasAllLabels(nil) {
		t.Error("no required labels should pass")
	}
}
