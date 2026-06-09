package prompt

import (
	"regexp"
	"sort"
	"strings"
)

// Strict unknown-variable checking. osteele/liquid renders undefined variables
// as empty strings without error, but SPEC sections 5.4 and 12 require unknown
// variables to fail rendering. This file statically scans the template for
// value-position variable references whose root identifier is not one of the
// known bindings (issue, attempt), the loop helpers, or a template-local
// introduced by for/tablerow/assign/capture. It is deliberately conservative:
// when a token's role is ambiguous it is not flagged, so valid templates are
// never rejected. (Unknown filters and tags are already rejected by the engine.)

var (
	outputRe = regexp.MustCompile(`(?s)\{\{-?(.*?)-?\}\}`)
	tagRe    = regexp.MustCompile(`(?s)\{%-?(.*?)-?%\}`)

	// rawOrCommentRe matches a whole raw/comment block. Their contents are
	// literal (raw) or discarded (comment), never evaluated, so they must be
	// removed before scanning to avoid flagging literal {{ ... }} as variables.
	rawOrCommentRe = regexp.MustCompile(`(?s)\{%-?\s*raw\s*-?%\}.*?\{%-?\s*endraw\s*-?%\}|\{%-?\s*comment\s*-?%\}.*?\{%-?\s*endcomment\s*-?%\}`)
)

// stripLiteralBlocks blanks out raw/comment block contents (and the surrounding
// tags) so the strict scanner only sees evaluated template regions.
func stripLiteralBlocks(template string) string {
	return rawOrCommentRe.ReplaceAllString(template, "")
}

// knownIssueFields are the normalized issue keys exposed to templates (the keys
// produced by issueToMap). A reference to issue.<other> is a typo / unknown
// variable.
var knownIssueFields = map[string]bool{
	"id": true, "identifier": true, "title": true, "description": true,
	"priority": true, "state": true, "branch_name": true, "url": true,
	"labels": true, "blocked_by": true, "created_at": true, "updated_at": true,
}

// liquidKeywords are operators, literals, and tag modifiers that look like
// identifiers but are not variable references.
var liquidKeywords = map[string]bool{
	"true": true, "false": true, "nil": true, "null": true, "empty": true,
	"blank": true, "and": true, "or": true, "not": true, "contains": true,
	"in": true, "by": true, "as": true, "with": true, "reversed": true,
	"offset": true, "limit": true, "range": true, "cols": true,
	"continue": true, "break": true,
}

// pathRef is a value-position variable reference: its root identifier and the
// first property after it (empty when the reference is just the root).
type pathRef struct {
	root      string
	firstProp string
}

// findUnknownRootVars returns the sorted set of unknown variable references in
// the template, given the allowed root identifiers.
func findUnknownRootVars(template string, allowed map[string]bool) []string {
	template = stripLiteralBlocks(template)
	unknown := map[string]bool{}

	record := func(refs []pathRef) {
		for _, r := range refs {
			switch {
			case !allowed[r.root]:
				unknown[r.root] = true
			case r.root == "issue" && r.firstProp != "" && !knownIssueFields[r.firstProp]:
				unknown["issue."+r.firstProp] = true
			}
		}
	}

	for _, m := range outputRe.FindAllStringSubmatch(template, -1) {
		record(tokenizeRoots(m[1]))
	}
	for _, m := range tagRe.FindAllStringSubmatch(template, -1) {
		if expr, ok := tagExpression(strings.TrimSpace(m[1])); ok {
			record(tokenizeRoots(expr))
		}
	}

	out := make([]string, 0, len(unknown))
	for k := range unknown {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// allowedRoots returns the identifiers that may appear at the root of a value
// expression: the fixed bindings, the loop helpers, and template-local
// variables introduced by for/tablerow/assign/capture.
func allowedRoots(template string) map[string]bool {
	allowed := map[string]bool{
		"issue": true, "attempt": true, "forloop": true, "tablerowloop": true,
	}
	for _, m := range tagRe.FindAllStringSubmatch(stripLiteralBlocks(template), -1) {
		fields := strings.Fields(strings.TrimSpace(m[1]))
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "for", "tablerow", "capture":
			allowed[fields[1]] = true
		case "assign":
			// The local name is everything before '=', which may be glued to it
			// without spaces: {% assign x=value %} -> fields[1] == "x=value".
			name := fields[1]
			if eq := strings.IndexByte(name, '='); eq >= 0 {
				name = name[:eq]
			}
			if name != "" {
				allowed[name] = true
			}
		}
	}
	return allowed
}

// tagExpression returns the value-expression portion of a tag and whether the
// tag carries one. Tags without value expressions (capture, comment, endX,
// else, break, continue, raw) return ok=false.
func tagExpression(inner string) (string, bool) {
	fields := strings.Fields(inner)
	if len(fields) == 0 {
		return "", false
	}
	name := fields[0]
	rest := strings.TrimSpace(inner[len(name):])
	switch name {
	case "if", "unless", "elsif", "case", "when", "cycle", "echo", "include", "render":
		return rest, true
	case "for", "tablerow":
		// "<local> in <source> [modifiers]" — the source/modifiers carry refs.
		if idx := wordIndex(rest, "in"); idx >= 0 {
			return rest[idx+len("in"):], true
		}
		return "", false
	case "assign":
		if eq := strings.Index(rest, "="); eq >= 0 {
			return rest[eq+1:], true
		}
		return "", false
	default:
		return "", false
	}
}

// wordIndex returns the byte index of the standalone word w in s (surrounded by
// spaces), or -1.
func wordIndex(s, w string) int {
	for i := 0; i+len(w) <= len(s); i++ {
		if s[i:i+len(w)] != w {
			continue
		}
		beforeOK := i == 0 || s[i-1] == ' '
		afterOK := i+len(w) == len(s) || s[i+len(w)] == ' '
		if beforeOK && afterOK {
			return i
		}
	}
	return -1
}

// tokenizeRoots extracts value-position variable references from a Liquid
// expression. It skips quoted strings, filter names (after '|'), hash-key
// labels (identifier followed by ':'), keywords, and properties within a path.
func tokenizeRoots(expr string) []pathRef {
	var refs []pathRef
	rs := []rune(expr)
	n := len(rs)
	var prevSig rune
	for i := 0; i < n; {
		c := rs[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '\'' || c == '"':
			q := c
			i++
			for i < n && rs[i] != q {
				i++
			}
			if i < n {
				i++
			}
			prevSig = '"'
		case isIdentStart(c):
			start := i
			for i < n && isIdentPart(rs[i]) {
				i++
			}
			ident := string(rs[start:i])

			isFilterName := prevSig == '|'
			isProperty := prevSig == '.'
			isHashKey := nextNonSpace(rs, i) == ':'

			// Consume the rest of a path (.prop or [..]) so properties are not
			// treated as their own roots; capture the first property.
			firstProp := ""
			for i < n {
				if rs[i] == '.' {
					i++
					ps := i
					for i < n && isIdentPart(rs[i]) {
						i++
					}
					if firstProp == "" {
						firstProp = string(rs[ps:i])
					}
				} else if rs[i] == '[' {
					depth := 1
					i++
					for i < n && depth > 0 {
						switch rs[i] {
						case '[':
							depth++
						case ']':
							depth--
						}
						i++
					}
				} else {
					break
				}
			}

			if !isFilterName && !isProperty && !isHashKey && !liquidKeywords[ident] {
				refs = append(refs, pathRef{root: ident, firstProp: firstProp})
			}
			prevSig = 'x'
		default:
			prevSig = c
			i++
		}
	}
	return refs
}

func nextNonSpace(rs []rune, i int) rune {
	for i < len(rs) {
		if rs[i] != ' ' && rs[i] != '\t' {
			return rs[i]
		}
		i++
	}
	return 0
}

func isIdentStart(r rune) bool {
	return r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || (r >= '0' && r <= '9')
}
