package workspace

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ErrUnsafePath is returned when a computed workspace path would escape the
// configured workspace root (SPEC section 9.5 invariant 2).
var ErrUnsafePath = fmt.Errorf("unsafe_workspace_path")

// SanitizeKey derives the workspace directory name from an issue identifier by
// replacing every character outside [A-Za-z0-9._-] with '_' (SPEC sections 4.2
// and 9.5 invariant 3).
func SanitizeKey(identifier string) string {
	var b strings.Builder
	b.Grow(len(identifier))
	for _, r := range identifier {
		switch {
		case r >= 'A' && r <= 'Z',
			r >= 'a' && r <= 'z',
			r >= '0' && r <= '9',
			r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// WorkspacePath computes the absolute per-issue workspace path under root and
// validates that it stays inside root. Sanitization alone is not sufficient:
// identifiers like ".." survive sanitization (dots are allowed), so containment
// is enforced here (SPEC section 9.5).
func WorkspacePath(root, identifier string) (string, error) {
	key := SanitizeKey(identifier)
	if key == "" || key == "." || key == ".." {
		return "", fmt.Errorf("%w: identifier %q yields empty/relative key", ErrUnsafePath, identifier)
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root: %v", ErrUnsafePath, err)
	}
	absRoot = filepath.Clean(absRoot)

	path := filepath.Clean(filepath.Join(absRoot, key))
	if err := validateContainment(absRoot, path); err != nil {
		return "", err
	}
	return path, nil
}

// validateContainment requires path to be strictly inside root. Both must be
// cleaned absolute paths.
func validateContainment(root, path string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrUnsafePath, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %s escapes root %s", ErrUnsafePath, path, root)
	}
	return nil
}

// verifyResolvedContainment resolves symlinks in both root and path and
// re-validates containment. The lexical check in WorkspacePath cannot catch a
// symlink planted at the workspace path that points outside the root; since
// os.Stat and the agent cwd both follow symlinks, that would let the agent run
// outside the workspace root (SPEC section 15.2). Both paths must already exist.
// Resolving root as well allows a legitimately symlinked root (for example
// /tmp -> /private/tmp) without false rejection.
func verifyResolvedContainment(root, path string) error {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("%w: resolve root: %v", ErrUnsafePath, err)
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("%w: resolve path: %v", ErrUnsafePath, err)
	}
	return validateContainment(filepath.Clean(resolvedRoot), filepath.Clean(resolvedPath))
}

// ValidateCWD enforces SPEC section 9.5 invariant 1: the coding-agent working
// directory for a run MUST be exactly the per-issue workspace path. Both paths
// are compared after cleaning to absolute form.
func ValidateCWD(workspacePath, cwd string) error {
	absWS, err := filepath.Abs(workspacePath)
	if err != nil {
		return fmt.Errorf("%w: resolve workspace: %v", ErrUnsafePath, err)
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return fmt.Errorf("%w: resolve cwd: %v", ErrUnsafePath, err)
	}
	if filepath.Clean(absWS) != filepath.Clean(absCWD) {
		return fmt.Errorf("%w: cwd %s is not workspace %s", ErrUnsafePath, absCWD, absWS)
	}
	return nil
}
