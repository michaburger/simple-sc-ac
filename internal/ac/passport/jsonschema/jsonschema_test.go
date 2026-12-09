package jsonschema

import (
	"strings"
	"testing"
)

const testSchema = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "required": ["id", "items"],
  "properties": {
    "id":    {"$ref": "#/$defs/eui"},
    "n":     {"type": "integer", "minimum": 0, "maximum": 10},
    "x":     {"type": "number", "exclusiveMinimum": 0},
    "mode":  {"type": "number", "enum": [2, 8]},
    "name":  {"type": "string", "maxLength": 3},
    "flag":  {"type": ["boolean", "null"]},
    "items": {
      "type": "array", "minItems": 1,
      "items": {"allOf": [{"type": "object"}, {"not": {"required": ["items"]}}]}
    },
    "choice": {"oneOf": [{"type": "string"}, {"type": "integer"}]},
    "closed": {"type": "object", "additionalProperties": false, "properties": {"a": {"type": "string"}}}
  },
  "$defs": {"eui": {"type": "string", "pattern": "^[0-9A-F]{2}(?:-[0-9A-F]{2}){7}$"}}
}`

func mustCompile(t *testing.T, s string) *Schema {
	t.Helper()
	sc, err := Compile([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func check(t *testing.T, sc *Schema, doc string) []Error {
	t.Helper()
	v, err := Decode([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return sc.Validate(v)
}

func TestValid(t *testing.T) {
	sc := mustCompile(t, testSchema)
	doc := `{"id": "70-B3-D5-67-12-34-56-78", "n": 1.0, "x": 1e-3, "mode": 8.0, "name": "äöü",
	         "flag": null, "items": [{}], "choice": 5, "closed": {"a": "b"}, "other": true}`
	if errs := check(t, sc, doc); len(errs) != 0 {
		t.Fatalf("want no errors, got %v", errs)
	}
}

func TestErrors(t *testing.T) {
	sc := mustCompile(t, testSchema)
	cases := []struct {
		doc, path, want string
	}{
		{`{"items": [{}]}`, "/id", "missing, required"},
		{`{"id": "70-b3-d5-67-12-34-56-78", "items": [{}]}`, "/id", "does not match"},
		{`{"id": 5, "items": [{}]}`, "/id", "want string, got number"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": []}`, "/items", "at least 1 items"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{"items": 1}]}`, "/items/0", "must not contain [\"items\"]"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [5]}`, "/items/0", "want object"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "n": 1.5}`, "/n", "want integer"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "n": -1}`, "/n", "at least 0"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "n": 11}`, "/n", "at most 10"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "x": 0}`, "/x", "more than 0"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "mode": 4}`, "/mode", "want one of [2,8]"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "name": "abcd"}`, "/name", "at most 3 characters"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "flag": 1}`, "/flag", "want boolean or null"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "choice": true}`, "/choice", "matches 0 of the 2"},
		{`{"id": "70-B3-D5-67-12-34-56-78", "items": [{}], "closed": {"b": 1}}`, "/closed/b", "not allowed"},
	}
	for _, c := range cases {
		errs := check(t, sc, c.doc)
		found := false
		for _, e := range errs {
			if e.Path == c.path && strings.Contains(e.Message, c.want) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: want %s: ...%s..., got %v", c.doc, c.path, c.want, errs)
		}
	}
}

func TestValidateAtAndProperties(t *testing.T) {
	sc := mustCompile(t, testSchema)
	v, _ := Decode([]byte(`"nope"`))
	errs, err := sc.ValidateAt("#/$defs/eui", v)
	if err != nil || len(errs) != 1 {
		t.Fatalf("want one error, got %v %v", errs, err)
	}
	if _, err := sc.ValidateAt("#/$defs/missing", v); err == nil {
		t.Fatal("want an error for a reference that does not resolve")
	}
	props, err := sc.Properties("#")
	if err != nil || len(props) != 9 || props[0] != "choice" {
		t.Fatalf("got %v %v", props, err)
	}
}

func TestCompileRefuses(t *testing.T) {
	for _, s := range []string{
		`{"type": "object", "dependentRequired": {"a": ["b"]}}`, // keyword not implemented
		`{"$ref": "#/$defs/nothing"}`,
		`{"$ref": "other.json#/x"}`,
		`{"pattern": "(?<=a)b"}`, // not RE2
		`{"type": "float"}`,
		`{"properties": {"a": 5}}`,
		`[]`,
	} {
		if _, err := Compile([]byte(s)); err == nil {
			t.Errorf("%s: want a compile error", s)
		}
	}
}

func TestDecodeStrict(t *testing.T) {
	for _, s := range []string{
		`{"a": 1, "a": 2}`,
		`{"a": {"b": 1, "b": 1}}`,
		`{"a": 1} {}`,
		`{"a": 1`,
		``,
	} {
		if _, err := Decode([]byte(s)); err == nil {
			t.Errorf("%q: want an error", s)
		}
	}
	v, err := Decode([]byte(`{"big": 18446744073709551615}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := v.(map[string]any)["big"]; got.(interface{ String() string }).String() != "18446744073709551615" {
		t.Fatalf("64 bit value changed: %v", got)
	}
}
