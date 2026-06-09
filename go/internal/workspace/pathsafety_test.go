package workspace

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSanitizeKey(t *testing.T) {
	cases := map[string]string{
		"MT-123":     "MT-123",
		"feat/login": "feat_login",
		"a b.c_d-e":  "a_b.c_d-e",
		"emoji😀x":    "emoji_x", // multibyte rune -> single underscore
		"weird:*?":   "weird___",
	}
	for in, want := range cases {
		if got := SanitizeKey(in); got != want {
			t.Errorf("SanitizeKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorkspacePathValid(t *testing.T) {
	root := "/tmp/symphony_ws"
	got, err := WorkspacePath(root, "MT-7")
	if err != nil {
		t.Fatal(err)
	}
	if got != filepath.Join(root, "MT-7") {
		t.Fatalf("path = %q", got)
	}
}

func TestWorkspacePathRejectsEscape(t *testing.T) {
	for _, id := range []string{"..", ".", "", "...."} {
		// ".." and "." are rejected outright; "...." sanitizes to "...." which is
		// a valid in-root name, so only the first three should error.
		_, err := WorkspacePath("/tmp/root", id)
		if id == "...." {
			if err != nil {
				t.Errorf("id %q unexpectedly rejected: %v", id, err)
			}
			continue
		}
		if !errors.Is(err, ErrUnsafePath) {
			t.Errorf("id %q: expected ErrUnsafePath, got %v", id, err)
		}
	}
}

func TestWorkspacePathSanitizedSlashStaysInRoot(t *testing.T) {
	// A slash would escape, but sanitization replaces it, keeping the path inside.
	got, err := WorkspacePath("/tmp/root", "a/../b")
	if err != nil {
		t.Fatal(err)
	}
	// "a/../b" sanitizes each '/' to '_', dots kept: "a_.._b" — stays in root.
	if got != filepath.Join("/tmp/root", "a_.._b") {
		t.Fatalf("path = %q", got)
	}
}

func TestValidateCWD(t *testing.T) {
	ws := "/tmp/root/MT-1"
	if err := ValidateCWD(ws, "/tmp/root/MT-1"); err != nil {
		t.Errorf("matching cwd rejected: %v", err)
	}
	if err := ValidateCWD(ws, "/tmp/root"); !errors.Is(err, ErrUnsafePath) {
		t.Errorf("mismatched cwd accepted: %v", err)
	}
}
