// Package jsonschema validates JSON values against a JSON Schema (draft 2020-12).
//
// It implements the keywords that the schemas of the mioty specifications use, not the
// whole standard. A schema that uses any other keyword is refused when it is compiled, so
// that a new schema version cannot end up checked only in part without anyone noticing.
// References are local only ("#/$defs/...").
package jsonschema

import (
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Schema is a compiled schema.
type Schema struct {
	root    any
	regexps map[string]*regexp.Regexp
}

// Error is one place where a value does not match the schema.
type Error struct {
	Path    string // JSON Pointer into the value, "" for the value itself
	Message string
}

func (e Error) String() string {
	if e.Path == "" {
		return e.Message
	}
	return e.Path + ": " + e.Message
}

// keywords this package understands. Annotations are accepted and ignored.
var keywords = map[string]bool{
	"$schema": true, "$id": true, "$comment": true, "$defs": true, "$ref": true,
	"title": true, "description": true, "default": true, "examples": true,
	"type": true, "enum": true, "const": true,
	"properties": true, "required": true, "additionalProperties": true,
	"items": true, "minItems": true, "maxItems": true,
	"allOf": true, "anyOf": true, "oneOf": true, "not": true,
	"pattern": true, "minLength": true, "maxLength": true,
	"minimum": true, "maximum": true, "exclusiveMinimum": true, "exclusiveMaximum": true,
}

// Compile parses and checks a schema document.
func Compile(data []byte) (*Schema, error) {
	root, err := Decode(data)
	if err != nil {
		return nil, err
	}
	s := &Schema{root: root, regexps: map[string]*regexp.Regexp{}}
	if err := s.check(root, "#"); err != nil {
		return nil, err
	}
	return s, nil
}

// check walks every subschema once, so that problems show up at compile time and not
// in the middle of a validation.
func (s *Schema) check(node any, at string) error {
	switch n := node.(type) {
	case bool:
		return nil
	case map[string]any:
		for k, v := range n {
			if !keywords[k] {
				return fmt.Errorf("jsonschema: %s: keyword %q is not supported", at, k)
			}
			switch k {
			case "$ref":
				ref, ok := v.(string)
				if !ok {
					return fmt.Errorf("jsonschema: %s: $ref is not a string", at)
				}
				if _, err := s.resolve(ref); err != nil {
					return fmt.Errorf("jsonschema: %s: %w", at, err)
				}
			case "$defs", "properties":
				m, ok := v.(map[string]any)
				if !ok {
					return fmt.Errorf("jsonschema: %s: %s is not an object", at, k)
				}
				for name, sub := range m {
					if err := s.check(sub, at+"/"+k+"/"+escape(name)); err != nil {
						return err
					}
				}
			case "items", "not", "additionalProperties":
				if err := s.check(v, at+"/"+k); err != nil {
					return err
				}
			case "allOf", "anyOf", "oneOf":
				arr, ok := v.([]any)
				if !ok || len(arr) == 0 {
					return fmt.Errorf("jsonschema: %s: %s is not a non-empty array", at, k)
				}
				for i, sub := range arr {
					if err := s.check(sub, at+"/"+k+"/"+strconv.Itoa(i)); err != nil {
						return err
					}
				}
			case "pattern":
				p, ok := v.(string)
				if !ok {
					return fmt.Errorf("jsonschema: %s: pattern is not a string", at)
				}
				re, err := regexp.Compile(p)
				if err != nil {
					return fmt.Errorf("jsonschema: %s: pattern: %w", at, err)
				}
				s.regexps[p] = re
			case "type":
				var types []any
				switch t := v.(type) {
				case string:
					types = []any{t}
				case []any:
					types = t
				default:
					return fmt.Errorf("jsonschema: %s: type is not a string or an array", at)
				}
				for _, t := range types {
					switch t {
					case "null", "boolean", "object", "array", "number", "integer", "string":
					default:
						return fmt.Errorf("jsonschema: %s: unknown type %v", at, t)
					}
				}
			case "required":
				arr, ok := v.([]any)
				if !ok {
					return fmt.Errorf("jsonschema: %s: required is not an array", at)
				}
				for _, r := range arr {
					if _, ok := r.(string); !ok {
						return fmt.Errorf("jsonschema: %s: required holds a non-string", at)
					}
				}
			case "enum":
				if _, ok := v.([]any); !ok {
					return fmt.Errorf("jsonschema: %s: enum is not an array", at)
				}
			case "minItems", "maxItems", "minLength", "maxLength":
				if n, ok := toRat(v); !ok || !n.IsInt() || n.Sign() < 0 {
					return fmt.Errorf("jsonschema: %s: %s is not a non-negative integer", at, k)
				}
			case "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum":
				if _, ok := toRat(v); !ok {
					return fmt.Errorf("jsonschema: %s: %s is not a number", at, k)
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("jsonschema: %s: a schema is an object or a boolean", at)
	}
}

// resolve finds the subschema a local reference points to.
func (s *Schema) resolve(ref string) (any, error) {
	if ref != "#" && !strings.HasPrefix(ref, "#/") {
		return nil, fmt.Errorf("reference %q: only local references are supported", ref)
	}
	node := s.root
	if ref == "#" {
		return node, nil
	}
	for _, part := range strings.Split(ref[2:], "/") {
		part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
		m, ok := node.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("reference %q does not resolve", ref)
		}
		if node, ok = m[part]; !ok {
			return nil, fmt.Errorf("reference %q does not resolve", ref)
		}
	}
	return node, nil
}

// Validate checks a value, as returned by Decode, against the whole schema.
func (s *Schema) Validate(v any) []Error {
	return s.validate(s.root, v, "")
}

// ValidateAt checks a value against the subschema a local reference points to, for
// example "#/$defs/fields".
func (s *Schema) ValidateAt(ref string, v any) ([]Error, error) {
	node, err := s.resolve(ref)
	if err != nil {
		return nil, err
	}
	return s.validate(node, v, ""), nil
}

// Properties returns the names under "properties" of the subschema at ref, sorted. It
// tells a caller which fields a version of a format defines.
func (s *Schema) Properties(ref string) ([]string, error) {
	node, err := s.resolve(ref)
	if err != nil {
		return nil, err
	}
	m, _ := node.(map[string]any)
	props, _ := m["properties"].(map[string]any)
	names := make([]string, 0, len(props))
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	return names, nil
}

func (s *Schema) validate(node, v any, path string) []Error {
	switch n := node.(type) {
	case bool:
		if n {
			return nil
		}
		return []Error{{path, "not allowed here"}}
	case map[string]any:
		return s.validateObject(n, v, path)
	}
	return nil
}

func (s *Schema) validateObject(n map[string]any, v any, path string) []Error {
	var errs []Error
	add := func(msg string, args ...any) { errs = append(errs, Error{path, fmt.Sprintf(msg, args...)}) }

	if ref, ok := n["$ref"].(string); ok {
		target, _ := s.resolve(ref) // checked at compile time
		errs = append(errs, s.validate(target, v, path)...)
	}
	if t, ok := n["type"]; ok && !matchesType(t, v) {
		add("want %s, got %s", typeList(t), typeOf(v))
		return errs // the remaining keywords would only repeat the same problem
	}
	if e, ok := n["enum"].([]any); ok {
		found := false
		for _, c := range e {
			if equal(c, v) {
				found = true
				break
			}
		}
		if !found {
			add("want one of %s", show(e))
		}
	}
	if c, ok := n["const"]; ok && !equal(c, v) {
		add("want %s", show(c))
	}

	switch val := v.(type) {
	case map[string]any:
		if req, ok := n["required"].([]any); ok {
			for _, r := range req {
				if _, ok := val[r.(string)]; !ok {
					errs = append(errs, Error{path + "/" + escape(r.(string)), "missing, required"})
				}
			}
		}
		props, _ := n["properties"].(map[string]any)
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if sub, ok := props[k]; ok {
				errs = append(errs, s.validate(sub, val[k], path+"/"+escape(k))...)
			} else if ap, ok := n["additionalProperties"]; ok {
				errs = append(errs, s.validate(ap, val[k], path+"/"+escape(k))...)
			}
		}
	case []any:
		if min, ok := toInt(n["minItems"]); ok && len(val) < min {
			add("want at least %d items, got %d", min, len(val))
		}
		if max, ok := toInt(n["maxItems"]); ok && len(val) > max {
			add("want at most %d items, got %d", max, len(val))
		}
		if items, ok := n["items"]; ok {
			for i, item := range val {
				errs = append(errs, s.validate(items, item, path+"/"+strconv.Itoa(i))...)
			}
		}
	case string:
		count := utf8.RuneCountInString(val)
		if min, ok := toInt(n["minLength"]); ok && count < min {
			add("want at least %d characters, got %d", min, count)
		}
		if max, ok := toInt(n["maxLength"]); ok && count > max {
			add("want at most %d characters, got %d", max, count)
		}
		if p, ok := n["pattern"].(string); ok && !s.regexps[p].MatchString(val) {
			add("%q does not match %s", val, p)
		}
	default:
		if num, ok := toRat(v); ok {
			cmp := func(kw string, bad func(int) bool, words string) {
				if lim, ok := toRat(n[kw]); ok && bad(num.Cmp(lim)) {
					add("want %s %s", words, lim.RatString())
				}
			}
			cmp("minimum", func(c int) bool { return c < 0 }, "at least")
			cmp("maximum", func(c int) bool { return c > 0 }, "at most")
			cmp("exclusiveMinimum", func(c int) bool { return c <= 0 }, "more than")
			cmp("exclusiveMaximum", func(c int) bool { return c >= 0 }, "less than")
		}
	}

	if all, ok := n["allOf"].([]any); ok {
		for _, sub := range all {
			errs = append(errs, s.validate(sub, v, path)...)
		}
	}
	if any_, ok := n["anyOf"].([]any); ok {
		matched := 0
		for _, sub := range any_ {
			if len(s.validate(sub, v, path)) == 0 {
				matched++
				break
			}
		}
		if matched == 0 {
			add("matches none of the %d alternatives", len(any_))
		}
	}
	if one, ok := n["oneOf"].([]any); ok {
		matched := 0
		for _, sub := range one {
			if len(s.validate(sub, v, path)) == 0 {
				matched++
			}
		}
		if matched != 1 {
			add("matches %d of the %d alternatives, want exactly one", matched, len(one))
		}
	}
	if not, ok := n["not"]; ok && len(s.validate(not, v, path)) == 0 {
		// The common use is "not": {"required": [...]}, which reads better spelled out.
		if m, ok := not.(map[string]any); ok && len(m) == 1 {
			if req, ok := m["required"].([]any); ok {
				add("must not contain %s", show(req))
				return errs
			}
		}
		add("matches a schema it must not match")
	}
	return errs
}

func matchesType(t, v any) bool {
	switch tt := t.(type) {
	case string:
		return isType(tt, v)
	case []any:
		for _, x := range tt {
			if s, ok := x.(string); ok && isType(s, v) {
				return true
			}
		}
	}
	return false
}

func isType(t string, v any) bool {
	switch t {
	case "null":
		return v == nil
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := toRat(v)
		return ok
	case "integer":
		r, ok := toRat(v)
		return ok && r.IsInt()
	}
	return false
}

func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	}
	if _, ok := toRat(v); ok {
		return "number"
	}
	return fmt.Sprintf("%T", v)
}

func typeList(t any) string {
	if arr, ok := t.([]any); ok {
		parts := make([]string, len(arr))
		for i, x := range arr {
			parts[i] = fmt.Sprint(x)
		}
		return strings.Join(parts, " or ")
	}
	return fmt.Sprint(t)
}

// toRat reads a JSON number exactly. Values from Decode are json.Number, the other
// types are accepted for values built in code.
func toRat(v any) (*big.Rat, bool) {
	switch n := v.(type) {
	case json.Number:
		r, ok := new(big.Rat).SetString(string(n))
		return r, ok
	case float64:
		return new(big.Rat).SetFloat64(n), true
	case int:
		return new(big.Rat).SetInt64(int64(n)), true
	case int64:
		return new(big.Rat).SetInt64(n), true
	case uint64:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(n)), true
	}
	return nil, false
}

func toInt(v any) (int, bool) {
	r, ok := toRat(v)
	if !ok || !r.IsInt() || !r.Num().IsInt64() {
		return 0, false
	}
	return int(r.Num().Int64()), true
}

// equal compares two JSON values, numbers by value, so that 1 and 1.0 are equal.
func equal(a, b any) bool {
	ra, aNum := toRat(a)
	rb, bNum := toRat(b)
	if aNum || bNum {
		return aNum && bNum && ra.Cmp(rb) == 0
	}
	switch av := a.(type) {
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, x := range av {
			y, ok := bv[k]
			if !ok || !equal(x, y) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equal(av[i], bv[i]) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func escape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "~", "~0"), "/", "~1")
}
