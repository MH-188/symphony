package prompt

import (
	"errors"
	"strings"
	"testing"
	"time"

	"symphony/go/internal/tracker"
)

func ptr(n int) *int { return &n }

func sampleIssue() tracker.Issue {
	created := time.Date(2026, 2, 24, 20, 10, 12, 0, time.UTC)
	p := 2
	return tracker.Issue{
		ID:          "abc123",
		Identifier:  "MT-7",
		Title:       "Add login",
		Description: "Implement the login flow",
		Priority:    &p,
		State:       "In Progress",
		URL:         "https://tracker/MT-7",
		Labels:      []string{"symphony", "backend"},
		BlockedBy:   []tracker.Blocker{{ID: "b1", Identifier: "MT-3", State: "Todo"}},
		CreatedAt:   &created,
	}
}

func render(t *testing.T, tmpl string, issue tracker.Issue, attempt *int) (string, error) {
	t.Helper()
	r, err := New(tmpl)
	if err != nil {
		return "", err
	}
	return r.Render(issue, attempt)
}

func TestRenderBasicFields(t *testing.T) {
	out, err := render(t, "Issue {{ issue.identifier }}: {{ issue.title }}", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Issue MT-7: Add login" {
		t.Fatalf("out = %q", out)
	}
}

func TestRenderAttemptConditional(t *testing.T) {
	tmpl := "{% if attempt %}retry {{ attempt }}{% else %}first{% endif %}"

	out, err := render(t, tmpl, sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "first" {
		t.Fatalf("first attempt out = %q", out)
	}

	out, err = render(t, tmpl, sampleIssue(), ptr(3))
	if err != nil {
		t.Fatal(err)
	}
	if out != "retry 3" {
		t.Fatalf("retry out = %q", out)
	}
}

func TestRenderLabelsLoop(t *testing.T) {
	out, err := render(t, "{% for l in issue.labels %}[{{ l }}]{% endfor %}", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "[symphony][backend]" {
		t.Fatalf("out = %q", out)
	}
}

func TestRenderBlockersLoop(t *testing.T) {
	out, err := render(t, "{% for b in issue.blocked_by %}{{ b.identifier }}={{ b.state }}{% endfor %}", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "MT-3=Todo" {
		t.Fatalf("out = %q", out)
	}
}

func TestRenderFilterValid(t *testing.T) {
	out, err := render(t, "{{ issue.identifier | upcase }} {{ issue.title | default: \"none\" }}", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "MT-7 Add login" {
		t.Fatalf("out = %q", out)
	}
}

func TestAssignLocalSpaced(t *testing.T) {
	out, err := render(t, "{% assign x = issue.title %}{{ x }}", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Add login" {
		t.Fatalf("out = %q", out)
	}
}

func TestAssignLocalNoSpaces(t *testing.T) {
	// Valid Liquid `assign x=value`; the local must be recognized, not flagged.
	out, err := render(t, "{% assign x=issue.title %}{{ x }}", sampleIssue(), nil)
	if err != nil {
		t.Fatalf("no-space assign wrongly rejected: %v", err)
	}
	if out != "Add login" {
		t.Fatalf("out = %q", out)
	}
}

func TestRawBlockNotScanned(t *testing.T) {
	out, err := render(t, "{% raw %}use {{ placeholder }} here{% endraw %}", sampleIssue(), nil)
	if err != nil {
		t.Fatalf("raw block wrongly rejected: %v", err)
	}
	if out != "use {{ placeholder }} here" {
		t.Fatalf("out = %q", out)
	}
}

func TestCommentBlockNotScanned(t *testing.T) {
	out, err := render(t, "{% comment %}{{ foo }} ignored{% endcomment %}done", sampleIssue(), nil)
	if err != nil {
		t.Fatalf("comment block wrongly rejected: %v", err)
	}
	if out != "done" {
		t.Fatalf("out = %q", out)
	}
}

func TestUnknownVariableStillCaughtOutsideRaw(t *testing.T) {
	// A raw block must not mask a real unknown variable elsewhere.
	_, err := render(t, "{% raw %}{{ ok }}{% endraw %}{{ nope }}", sampleIssue(), nil)
	if !errors.Is(err, ErrTemplateRender) {
		t.Fatalf("expected ErrTemplateRender for real unknown var, got %v", err)
	}
}

func TestUnknownVariableFails(t *testing.T) {
	_, err := render(t, "Hello {{ nope }}", sampleIssue(), nil)
	if !errors.Is(err, ErrTemplateRender) {
		t.Fatalf("expected ErrTemplateRender, got %v", err)
	}
	if !strings.Contains(err.Error(), "nope") {
		t.Errorf("error should name the variable: %v", err)
	}
}

func TestUnknownVariableInConditionFails(t *testing.T) {
	_, err := render(t, "{% if foo %}x{% endif %}", sampleIssue(), nil)
	if !errors.Is(err, ErrTemplateRender) {
		t.Fatalf("expected ErrTemplateRender, got %v", err)
	}
}

func TestUnknownIssueFieldFails(t *testing.T) {
	_, err := render(t, "{{ issue.titel }}", sampleIssue(), nil)
	if !errors.Is(err, ErrTemplateRender) {
		t.Fatalf("expected ErrTemplateRender for typo'd field, got %v", err)
	}
	if !strings.Contains(err.Error(), "issue.titel") {
		t.Errorf("error should name the field: %v", err)
	}
}

func TestKnownIssueFieldsDoNotFail(t *testing.T) {
	tmpl := "{{ issue.id }}{{ issue.state }}{{ issue.url }}{{ issue.branch_name }}{{ issue.priority }}{{ issue.created_at }}"
	if _, err := render(t, tmpl, sampleIssue(), nil); err != nil {
		t.Fatalf("known fields rejected: %v", err)
	}
}

func TestUnknownFilterFails(t *testing.T) {
	// The engine rejects unknown filters; class may be parse or render.
	_, err := render(t, "{{ issue.title | bogusfilter }}", sampleIssue(), nil)
	if err == nil {
		t.Fatal("expected error for unknown filter")
	}
	if !errors.Is(err, ErrTemplateParse) && !errors.Is(err, ErrTemplateRender) {
		t.Fatalf("unexpected error class: %v", err)
	}
}

func TestParseErrorOnUnclosedBlock(t *testing.T) {
	_, err := New("{% if attempt %}no end")
	if !errors.Is(err, ErrTemplateParse) {
		t.Fatalf("expected ErrTemplateParse, got %v", err)
	}
}

func TestEmptyTemplateUsesDefault(t *testing.T) {
	out, err := render(t, "   \n  ", sampleIssue(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != DefaultPrompt {
		t.Fatalf("out = %q, want default", out)
	}
}

func TestNullablesRenderEmpty(t *testing.T) {
	issue := tracker.Issue{ID: "x", Identifier: "MT-1", Title: "t", State: "Todo"}
	out, err := render(t, "[{{ issue.priority }}][{{ issue.created_at }}][{{ issue.description }}]", issue, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "[][][]" {
		t.Fatalf("nullables out = %q", out)
	}
}
