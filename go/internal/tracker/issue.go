// Package tracker defines the issue-tracker adapter boundary and the normalized
// issue model shared by orchestration, prompt rendering, and observability
// (SPEC sections 4.1.1 and 11).
package tracker

import (
	"strings"
	"time"
)

// Blocker is a normalized reference to an issue that blocks another
// (SPEC section 4.1.1). Fields may be empty when the tracker omits them.
type Blocker struct {
	ID         string
	Identifier string
	State      string
}

// Issue is the normalized issue record (SPEC section 4.1.1). Nullable scalar
// fields use pointers; nullable strings use the empty string.
type Issue struct {
	ID          string
	Identifier  string
	Title       string
	Description string
	Priority    *int // lower is higher priority; nil = unknown, sorts last
	State       string
	BranchName  string
	URL         string
	Labels      []string // normalized lowercase, trimmed
	BlockedBy   []Blocker
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
}

// NormalizeState returns the canonical form used for state comparison
// (SPEC section 4.2: compare states after lowercasing).
func NormalizeState(state string) string {
	return strings.ToLower(strings.TrimSpace(state))
}

// NormalizeLabels trims and lowercases label names (SPEC section 11.3).
func NormalizeLabels(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, l := range labels {
		out = append(out, strings.ToLower(strings.TrimSpace(l)))
	}
	return out
}

// StateIn reports whether state (compared case-insensitively) is in set.
func StateIn(state string, set []string) bool {
	norm := NormalizeState(state)
	for _, s := range set {
		if NormalizeState(s) == norm {
			return true
		}
	}
	return false
}

// HasAllLabels reports whether the issue carries every required label. Matching
// ignores case and surrounding whitespace; a blank required label matches no
// issue (SPEC section 5.3.1).
func (i Issue) HasAllLabels(required []string) bool {
	have := make(map[string]struct{}, len(i.Labels))
	for _, l := range i.Labels {
		have[NormalizeState(l)] = struct{}{}
	}
	for _, r := range required {
		norm := NormalizeState(r)
		if norm == "" {
			return false
		}
		if _, ok := have[norm]; !ok {
			return false
		}
	}
	return true
}
