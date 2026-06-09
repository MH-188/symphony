package linear

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"symphony/go/internal/config"
	"symphony/go/internal/tracker"
)

var _ tracker.Tracker = (*Adapter)(nil)

// Adapter normalizes Linear GraphQL responses into the domain model.
type Adapter struct {
	client         *Client
	projectSlug    string
	activeStatesFn func() []string
	pageSize       int
}

const defaultPageSize = 50 // SPEC section 11.2

// NewAdapter builds a Linear adapter from tracker config. activeStatesFn returns
// the current active states for the candidate query; pass nil to use the static
// states in cfg. A dynamic function lets WORKFLOW.md reloads change the
// server-side state filter (SPEC section 6.2). httpClient may be nil.
func NewAdapter(cfg config.Tracker, activeStatesFn func() []string, httpClient *http.Client) (*Adapter, error) {
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("missing_tracker_api_key")
	}
	if cfg.ProjectSlug == "" {
		return nil, fmt.Errorf("missing_tracker_project_slug")
	}
	if activeStatesFn == nil {
		states := cfg.ActiveStates
		activeStatesFn = func() []string { return states }
	}
	return &Adapter{
		client:         NewClient(cfg.Endpoint, cfg.APIKey, httpClient),
		projectSlug:    cfg.ProjectSlug,
		activeStatesFn: activeStatesFn,
		pageSize:       defaultPageSize,
	}, nil
}

const issueFields = `
  id identifier title description priority url branchName createdAt updatedAt
  state { name }
  labels { nodes { name } }
  inverseRelations { nodes { type issue { id identifier state { name } } } }`

var candidateQuery = `query($projectSlug: String!, $states: [String!], $first: Int!, $after: String) {
  issues(first: $first, after: $after, filter: { project: { slugId: { eq: $projectSlug } }, state: { name: { in: $states } } }) {
    nodes {` + issueFields + `}
    pageInfo { hasNextPage endCursor }
  }
}`

const byIDsQuery = `query($ids: [ID!], $first: Int!, $after: String) {
  issues(first: $first, after: $after, filter: { id: { in: $ids } }) {
    nodes { id identifier state { name } labels { nodes { name } } }
    pageInfo { hasNextPage endCursor }
  }
}`

// FetchCandidateIssues returns issues in the configured active states.
func (a *Adapter) FetchCandidateIssues() ([]tracker.Issue, error) {
	return a.paginate(candidateQuery, map[string]any{
		"projectSlug": a.projectSlug,
		"states":      a.activeStatesFn(),
	})
}

// FetchIssuesByStates returns issues in the given states for the project. An
// empty input returns no issues without an API call (SPEC section 17.3).
func (a *Adapter) FetchIssuesByStates(stateNames []string) ([]tracker.Issue, error) {
	if len(stateNames) == 0 {
		return nil, nil
	}
	return a.paginate(candidateQuery, map[string]any{
		"projectSlug": a.projectSlug,
		"states":      stateNames,
	})
}

// FetchIssueStatesByIDs returns minimal normalized issues for the given IDs.
func (a *Adapter) FetchIssueStatesByIDs(issueIDs []string) ([]tracker.Issue, error) {
	if len(issueIDs) == 0 {
		return nil, nil
	}
	return a.paginate(byIDsQuery, map[string]any{"ids": issueIDs})
}

type issuesResponse struct {
	Issues struct {
		Nodes    []issueNode `json:"nodes"`
		PageInfo struct {
			HasNextPage bool    `json:"hasNextPage"`
			EndCursor   *string `json:"endCursor"`
		} `json:"pageInfo"`
	} `json:"issues"`
}

// paginate runs the query across all pages, preserving order (SPEC section 11.2).
func (a *Adapter) paginate(query string, vars map[string]any) ([]tracker.Issue, error) {
	var all []tracker.Issue
	var after *string

	for {
		ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
		vars["first"] = a.pageSize
		vars["after"] = after

		var resp issuesResponse
		err := a.client.Do(ctx, query, vars, &resp)
		cancel()
		if err != nil {
			return nil, err
		}

		for _, node := range resp.Issues.Nodes {
			all = append(all, normalizeIssue(node))
		}

		if !resp.Issues.PageInfo.HasNextPage {
			return all, nil
		}
		if resp.Issues.PageInfo.EndCursor == nil || *resp.Issues.PageInfo.EndCursor == "" {
			return nil, fmt.Errorf("%w: hasNextPage with no endCursor", ErrMissingCursor)
		}
		after = resp.Issues.PageInfo.EndCursor
	}
}

// issueNode is the raw Linear issue shape.
type issueNode struct {
	ID          string   `json:"id"`
	Identifier  string   `json:"identifier"`
	Title       string   `json:"title"`
	Description *string  `json:"description"`
	Priority    *float64 `json:"priority"`
	URL         string   `json:"url"`
	BranchName  string   `json:"branchName"`
	CreatedAt   *string  `json:"createdAt"`
	UpdatedAt   *string  `json:"updatedAt"`
	State       *struct {
		Name string `json:"name"`
	} `json:"state"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
	InverseRelations struct {
		Nodes []struct {
			Type  string `json:"type"`
			Issue *struct {
				ID         string `json:"id"`
				Identifier string `json:"identifier"`
				State      *struct {
					Name string `json:"name"`
				} `json:"state"`
			} `json:"issue"`
		} `json:"nodes"`
	} `json:"inverseRelations"`
}

// normalizeIssue maps a raw node to the domain model (SPEC section 11.3).
func normalizeIssue(n issueNode) tracker.Issue {
	issue := tracker.Issue{
		ID:         n.ID,
		Identifier: n.Identifier,
		Title:      n.Title,
		URL:        n.URL,
		BranchName: n.BranchName,
	}
	if n.Description != nil {
		issue.Description = *n.Description
	}
	if n.State != nil {
		issue.State = n.State.Name
	}

	// Linear priority 0 means "no priority"; treat it as unknown so it sorts last
	// like null (SPEC sections 8.2, 11.3).
	if n.Priority != nil {
		if p := int(*n.Priority); p >= 1 && float64(p) == *n.Priority {
			issue.Priority = &p
		}
	}

	for _, l := range n.Labels.Nodes {
		issue.Labels = append(issue.Labels, l.Name)
	}
	issue.Labels = tracker.NormalizeLabels(issue.Labels)

	for _, rel := range n.InverseRelations.Nodes {
		if rel.Type != "blocks" || rel.Issue == nil {
			continue
		}
		b := tracker.Blocker{ID: rel.Issue.ID, Identifier: rel.Issue.Identifier}
		if rel.Issue.State != nil {
			b.State = rel.Issue.State.Name
		}
		issue.BlockedBy = append(issue.BlockedBy, b)
	}

	issue.CreatedAt = parseTime(n.CreatedAt)
	issue.UpdatedAt = parseTime(n.UpdatedAt)
	return issue
}

func parseTime(s *string) *time.Time {
	if s == nil || *s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, *s)
	if err != nil {
		return nil
	}
	return &t
}
