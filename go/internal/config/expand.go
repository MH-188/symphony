package config

import (
	"os"
	"path/filepath"
	"strings"
)

// expandVar resolves a value that is exactly a "$VAR_NAME" reference to the
// environment variable's value. Any other value is returned unchanged. This
// implements the SPEC section 6.1 rule that $VAR indirection applies only to
// values that explicitly reference an environment variable.
func expandVar(value string) string {
	if name, ok := envRef(value); ok {
		return os.Getenv(name)
	}
	return value
}

// envRef reports whether value is a single "$NAME" reference and returns NAME.
func envRef(value string) (string, bool) {
	if !strings.HasPrefix(value, "$") || len(value) < 2 {
		return "", false
	}
	name := value[1:]
	for _, r := range name {
		if !(r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) {
			return "", false
		}
	}
	return name, true
}

// expandPath applies path-only expansion (SPEC section 6.1): "~" home expansion,
// "$VAR" expansion for env-backed paths, then resolves relative paths against
// baseDir and normalizes to an absolute path.
func expandPath(value, baseDir string) string {
	value = expandVar(value)

	if value == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			value = home
		}
	} else if strings.HasPrefix(value, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			value = filepath.Join(home, value[2:])
		}
	}

	if value == "" {
		return value
	}

	if !filepath.IsAbs(value) {
		value = filepath.Join(baseDir, value)
	}
	return filepath.Clean(value)
}
