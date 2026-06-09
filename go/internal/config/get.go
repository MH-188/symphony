package config

import (
	"fmt"
	"math"
)

// Typed accessors over the decoded YAML map[string]any. They tolerate missing
// keys (returning zero values / defaults) but report type errors for values
// that cannot be coerced, so malformed config fails validation rather than
// silently degrading.

func getMap(m map[string]any, key string) (map[string]any, bool) {
	if m == nil {
		return map[string]any{}, false
	}
	if v, ok := m[key].(map[string]any); ok {
		return v, true
	}
	return map[string]any{}, false
}

func getMapRaw(m map[string]any, key string) map[string]any {
	v, _ := getMap(m, key)
	return v
}

func getString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return v
	case nil:
		return ""
	default:
		return fmt.Sprint(v)
	}
}

func getStringDefault(m map[string]any, key, def string) string {
	if m == nil || m[key] == nil {
		return def
	}
	if s := getString(m, key); s != "" {
		return s
	}
	return def
}

func getStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out = append(out, s)
		} else {
			out = append(out, fmt.Sprint(item))
		}
	}
	return out
}

func getStringSliceDefault(m map[string]any, key string, def []string) []string {
	if m == nil || m[key] == nil {
		return def
	}
	return getStringSlice(m, key)
}

func getIntOptional(m map[string]any, key string) (int, bool, error) {
	if m == nil || m[key] == nil {
		return 0, false, nil
	}
	n, ok := toInt(m[key])
	if !ok {
		return 0, false, fmt.Errorf("%w: %s must be an integer, got %T", ErrInvalidConfig, key, m[key])
	}
	return n, true, nil
}

func getIntDefault(m map[string]any, key string, def int) (int, error) {
	n, ok, err := getIntOptional(m, key)
	if err != nil {
		return 0, err
	}
	if !ok {
		return def, nil
	}
	return n, nil
}

func getPositiveDefault(m map[string]any, key string, def int) (int, error) {
	n, err := getIntDefault(m, key, def)
	if err != nil {
		return 0, err
	}
	if n <= 0 {
		return 0, fmt.Errorf("%w: %s must be positive, got %d", ErrInvalidConfig, key, n)
	}
	return n, nil
}

// toInt coerces YAML-decoded numeric values to int. YAML may decode integers as
// int or int64 and floats as float64; floats with a fractional part are not ints.
func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n != math.Trunc(n) {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}
