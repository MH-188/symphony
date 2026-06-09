// Package workflow loads WORKFLOW.md: a Markdown file with OPTIONAL YAML front
// matter (SPEC sections 5.1 and 5.2). It returns the raw front-matter config map
// and the trimmed prompt-template body, without applying typed defaults; that is
// the config package's job.
package workflow

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Error classes from SPEC section 5.5.
var (
	ErrMissingWorkflowFile = errors.New("missing_workflow_file")
	ErrWorkflowParse       = errors.New("workflow_parse_error")
	ErrFrontMatterNotAMap  = errors.New("workflow_front_matter_not_a_map")
)

// Definition is the parsed WORKFLOW.md payload (SPEC section 4.1.2).
type Definition struct {
	// Config is the YAML front-matter root object (not nested under a "config"
	// key). Empty map when front matter is absent.
	Config map[string]any
	// PromptTemplate is the trimmed Markdown body after the front matter.
	PromptTemplate string
}

const fence = "---"

// Load reads and parses the workflow file at path.
func Load(path string) (*Definition, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrMissingWorkflowFile, path, err)
	}
	return Parse(string(raw))
}

// Parse splits front matter from body and decodes the front matter as YAML.
func Parse(content string) (*Definition, error) {
	front, body, hasFront := splitFrontMatter(content)

	if !hasFront {
		return &Definition{
			Config:         map[string]any{},
			PromptTemplate: strings.TrimSpace(content),
		}, nil
	}

	var decoded any
	if err := yaml.Unmarshal([]byte(front), &decoded); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrWorkflowParse, err)
	}

	cfg, ok := normalizeMap(decoded)
	if !ok {
		// A nil decode (empty front matter) is treated as an empty map; any other
		// non-map YAML is an error per SPEC section 5.2.
		if decoded == nil {
			cfg = map[string]any{}
		} else {
			return nil, fmt.Errorf("%w: front matter decoded to %T", ErrFrontMatterNotAMap, decoded)
		}
	}

	return &Definition{
		Config:         cfg,
		PromptTemplate: strings.TrimSpace(body),
	}, nil
}

// splitFrontMatter returns (frontMatter, body, hasFrontMatter). Front matter is
// present only when the file's first non-empty content line is a "---" fence and
// a closing "---" fence exists.
func splitFrontMatter(content string) (string, string, bool) {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != fence {
		return "", normalized, false
	}

	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == fence {
			front := strings.Join(lines[1:i], "\n")
			body := strings.Join(lines[i+1:], "\n")
			return front, body, true
		}
	}

	// Opening fence with no closing fence: treat whole file as body.
	return "", normalized, false
}

// normalizeMap converts a yaml.v3 decode result into map[string]any with string
// keys, recursively, so downstream config code can use string lookups.
func normalizeMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[k] = normalizeValue(val)
		}
		return out, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for k, val := range m {
			out[fmt.Sprint(k)] = normalizeValue(val)
		}
		return out, true
	default:
		return nil, false
	}
}

func normalizeValue(v any) any {
	switch t := v.(type) {
	case map[string]any, map[any]any:
		m, _ := normalizeMap(t)
		return m
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalizeValue(item)
		}
		return out
	default:
		return v
	}
}
