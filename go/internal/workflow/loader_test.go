package workflow

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseFrontMatterAndBody(t *testing.T) {
	content := "---\ntracker:\n  kind: linear\n---\nHello {{ issue.title }}\n"
	def, err := Parse(content)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if def.PromptTemplate != "Hello {{ issue.title }}" {
		t.Fatalf("body = %q", def.PromptTemplate)
	}
	tracker, ok := def.Config["tracker"].(map[string]any)
	if !ok {
		t.Fatalf("tracker not a map: %T", def.Config["tracker"])
	}
	if tracker["kind"] != "linear" {
		t.Fatalf("kind = %v", tracker["kind"])
	}
}

func TestParseNoFrontMatter(t *testing.T) {
	def, err := Parse("Just a prompt body\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(def.Config) != 0 {
		t.Fatalf("expected empty config, got %v", def.Config)
	}
	if def.PromptTemplate != "Just a prompt body" {
		t.Fatalf("body = %q", def.PromptTemplate)
	}
}

func TestParseEmptyFrontMatter(t *testing.T) {
	def, err := Parse("---\n---\nbody\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(def.Config) != 0 {
		t.Fatalf("expected empty config map, got %v", def.Config)
	}
}

func TestParseNonMapFrontMatter(t *testing.T) {
	_, err := Parse("---\n- a\n- b\n---\nbody\n")
	if !errors.Is(err, ErrFrontMatterNotAMap) {
		t.Fatalf("expected ErrFrontMatterNotAMap, got %v", err)
	}
}

func TestParseInvalidYAML(t *testing.T) {
	_, err := Parse("---\nkey: : :\n---\nbody\n")
	if !errors.Is(err, ErrWorkflowParse) {
		t.Fatalf("expected ErrWorkflowParse, got %v", err)
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.md"))
	if !errors.Is(err, ErrMissingWorkflowFile) {
		t.Fatalf("expected ErrMissingWorkflowFile, got %v", err)
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "WORKFLOW.md")
	if err := os.WriteFile(path, []byte("---\ntracker:\n  kind: linear\n---\nbody"), 0o600); err != nil {
		t.Fatal(err)
	}
	def, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if def.PromptTemplate != "body" {
		t.Fatalf("body = %q", def.PromptTemplate)
	}
}
