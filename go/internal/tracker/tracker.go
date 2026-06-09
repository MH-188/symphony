package tracker

// Tracker is the issue-tracker adapter boundary. Implementations normalize
// tracker payloads into the Issue model. The three operations are REQUIRED by
// SPEC section 11.1.
type Tracker interface {
	// FetchCandidateIssues returns issues in the configured active states for
	// the configured project.
	FetchCandidateIssues() ([]Issue, error)

	// FetchIssuesByStates returns issues in the given states. Used for startup
	// terminal-workspace cleanup. An empty input returns no issues without a
	// backend call (SPEC section 17.3).
	FetchIssuesByStates(stateNames []string) ([]Issue, error)

	// FetchIssueStatesByIDs returns minimal normalized issues for the given IDs.
	// Used for active-run reconciliation.
	FetchIssueStatesByIDs(issueIDs []string) ([]Issue, error)
}
