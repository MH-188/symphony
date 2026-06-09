// Package prompt renders the per-issue prompt from the workflow template
// (SPEC sections 5.4 and 12). It uses a Liquid-compatible engine with strict
// checking: unknown filters/tags are rejected by the engine, and unknown
// variables are rejected by the strict scanner in strict.go.
package prompt

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/osteele/liquid"

	"symphony/go/internal/tracker"
)

// Error classes from SPEC section 5.5.
var (
	ErrTemplateParse  = errors.New("template_parse_error")
	ErrTemplateRender = errors.New("template_render_error")
)

// DefaultPrompt is the minimal fallback used when the workflow body is empty
// (SPEC section 5.4).
const DefaultPrompt = "You are working on an issue from Linear."

// engine is shared and stateless; liquid engines are safe to reuse.
var engine = liquid.NewEngine()

// Renderer is a parsed, strict-checked prompt template.
type Renderer struct {
	tmpl        *liquid.Template
	unknownVars []string
}

// New parses and strict-checks the template. A parse failure returns
// ErrTemplateParse; unknown-variable detection is deferred to Render so it maps
// to ErrTemplateRender per SPEC section 5.5.
func New(template string) (*Renderer, error) {
	body := strings.TrimSpace(template)
	if body == "" {
		body = DefaultPrompt
	}
	tmpl, err := engine.ParseString(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTemplateParse, err)
	}
	return &Renderer{
		tmpl:        tmpl,
		unknownVars: findUnknownRootVars(body, allowedRoots(body)),
	}, nil
}

// Render renders the template for one issue and attempt. attempt is nil on the
// first run and a pointer to the retry/continuation number otherwise
// (SPEC section 12.3). Failures return ErrTemplateRender.
func (r *Renderer) Render(issue tracker.Issue, attempt *int) (string, error) {
	if len(r.unknownVars) > 0 {
		return "", fmt.Errorf("%w: unknown variable(s): %s", ErrTemplateRender, strings.Join(r.unknownVars, ", "))
	}
	out, err := r.tmpl.RenderString(buildBindings(issue, attempt))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrTemplateRender, err)
	}
	return out, nil
}

// buildBindings assembles the template input variables (SPEC section 12.1).
func buildBindings(issue tracker.Issue, attempt *int) liquid.Bindings {
	var attemptVal any
	if attempt != nil {
		attemptVal = *attempt
	}
	return liquid.Bindings{
		"issue":   issueToMap(issue),
		"attempt": attemptVal,
	}
}

// issueToMap converts a normalized issue to string-keyed template data,
// preserving nested arrays/maps (SPEC section 12.2). Nullable values map to nil
// so Liquid renders them empty.
func issueToMap(i tracker.Issue) map[string]any {
	m := map[string]any{
		"id":          i.ID,
		"identifier":  i.Identifier,
		"title":       i.Title,
		"description": i.Description,
		"state":       i.State,
		"branch_name": i.BranchName,
		"url":         i.URL,
		"labels":      i.Labels,
		"blocked_by":  blockersToList(i.BlockedBy),
		"priority":    nil,
		"created_at":  nil,
		"updated_at":  nil,
	}
	if i.Priority != nil {
		m["priority"] = *i.Priority
	}
	if i.CreatedAt != nil {
		m["created_at"] = i.CreatedAt.UTC().Format(time.RFC3339)
	}
	if i.UpdatedAt != nil {
		m["updated_at"] = i.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return m
}

func blockersToList(blockers []tracker.Blocker) []any {
	out := make([]any, 0, len(blockers))
	for _, b := range blockers {
		out = append(out, map[string]any{
			"id":         b.ID,
			"identifier": b.Identifier,
			"state":      b.State,
		})
	}
	return out
}
