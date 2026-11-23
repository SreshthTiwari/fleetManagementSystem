package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
)

// Validate checks value (decoded JSON) against the subset of JSON Schema used
// by the tool definitions: type, enum, required, properties,
// additionalProperties:false, minimum/maximum, minLength/maxLength, pattern,
// items and maxItems. Error messages are written for an LLM to read and fix
// its own call.
func Validate(schema map[string]any, value any) error { return validate(schema, value, "arguments") }

func validate(s map[string]any, v any, path string) error {
	typ, _ := s["type"].(string)
	switch typ {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected object, got %s", path, kind(v))
		}
		props, _ := s["properties"].(map[string]any)
		if req := strList(s["required"]); req != nil {
			for _, r := range req {
				if _, present := obj[r]; !present {
					return fmt.Errorf("%s: missing required property %q", path, r)
				}
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			ps, known := props[k].(map[string]any)
			if !known {
				if ap, ok := s["additionalProperties"].(bool); ok && !ap {
					return fmt.Errorf("%s: unknown property %q (allowed: %s)", path, k, strings.Join(propNames(props), ", "))
				}
				continue
			}
			if err := validate(ps, obj[k], path+"."+k); err != nil {
				return err
			}
		}
	case "string":
		str, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s: expected string, got %s", path, kind(v))
		}
		if n, ok := num(s["minLength"]); ok && float64(len([]rune(str))) < n {
			return fmt.Errorf("%s: must be at least %d characters", path, int(n))
		}
		if n, ok := num(s["maxLength"]); ok && float64(len([]rune(str))) > n {
			return fmt.Errorf("%s: must be at most %d characters", path, int(n))
		}
		if p, ok := s["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(str) {
			return fmt.Errorf("%s: %q does not match required format %s", path, truncate(str, 40), p)
		}
	case "integer", "number":
		f, ok := toFloat(v)
		if !ok {
			return fmt.Errorf("%s: expected %s, got %s", path, typ, kind(v))
		}
		if typ == "integer" && f != math.Trunc(f) {
			return fmt.Errorf("%s: expected integer, got %v", path, f)
		}
		if n, ok := num(s["minimum"]); ok && f < n {
			return fmt.Errorf("%s: must be >= %v", path, n)
		}
		if n, ok := num(s["maximum"]); ok && f > n {
			return fmt.Errorf("%s: must be <= %v", path, n)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s: expected boolean, got %s", path, kind(v))
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s: expected array, got %s", path, kind(v))
		}
		if n, ok := num(s["maxItems"]); ok && float64(len(arr)) > n {
			return fmt.Errorf("%s: at most %d items", path, int(n))
		}
		if is, ok := s["items"].(map[string]any); ok {
			for i, e := range arr {
				if err := validate(is, e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	if enum := strList(s["enum"]); enum != nil {
		str, _ := v.(string)
		for _, e := range enum {
			if e == str {
				return nil
			}
		}
		return fmt.Errorf("%s: %q is not one of [%s]", path, truncate(str, 40), strings.Join(enum, ", "))
	}
	return nil
}

func propNames(p map[string]any) []string {
	out := make([]string, 0, len(p))
	for k := range p {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func kind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64, json.Number:
		return "number"
	}
	return fmt.Sprintf("%T", v)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// strList accepts both []string (Go literals) and []any (decoded JSON).
func strList(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}
