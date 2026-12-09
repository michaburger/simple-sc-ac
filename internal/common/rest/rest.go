// Package rest writes the JSON answers of the REST interfaces of simple-sc and simple-ac.
// An empty list is always [], never null, also inside objects and other lists.
package rest

import (
	"encoding"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"
)

// ContentType is the media type of every answer.
const ContentType = "application/json; charset=utf-8"

// Reply writes v as indented JSON with the status code.
func Reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(EmptyLists(v))
}

// Fail writes {"error": "..."} with the status code.
func Fail(w http.ResponseWriter, code int, err error) {
	Reply(w, code, map[string]string{"error": err.Error()})
}

// Decode reads one JSON value from body into v. Unknown fields are an error, so that a
// typo in a request does not go unnoticed.
func Decode(body io.Reader, v any) error {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// Limit returns the query parameter limit of a list request: 1 to 1000, default 50.
func Limit(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if n <= 0 || n > 1000 {
		return 50
	}
	return n
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// EmptyLists returns a copy of v in which every nil slice is an empty slice, so that
// JSON shows [] and not null. It walks structs, maps, slices, pointers and interfaces.
// Byte slices, values that marshal themselves and unexported fields stay as they are.
func EmptyLists(v any) any {
	if v == nil {
		return nil
	}
	return emptyLists(reflect.ValueOf(v)).Interface()
}

func emptyLists(v reflect.Value) reflect.Value {
	t := v.Type()
	if marshals(t) {
		return v
	}
	switch t.Kind() {
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return v
		}
		out := reflect.MakeSlice(t, v.Len(), v.Len())
		for i := range v.Len() {
			out.Index(i).Set(emptyLists(v.Index(i)))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeMapWithSize(t, v.Len())
		for it := v.MapRange(); it.Next(); {
			out.SetMapIndex(it.Key(), emptyLists(it.Value()))
		}
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return v
		}
		out := reflect.New(t.Elem())
		out.Elem().Set(emptyLists(v.Elem()))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(t).Elem()
		out.Set(emptyLists(v.Elem()))
		return out
	case reflect.Struct:
		out := reflect.New(t).Elem()
		out.Set(v)
		for i := range t.NumField() {
			if t.Field(i).IsExported() {
				out.Field(i).Set(emptyLists(v.Field(i)))
			}
		}
		return out
	}
	return v
}

// marshals reports whether values of t write their own JSON, e.g. time.Time.
func marshals(t reflect.Type) bool {
	for _, m := range []reflect.Type{jsonMarshaler, textMarshaler} {
		if t.Implements(m) || (t.Kind() != reflect.Pointer && reflect.PointerTo(t).Implements(m)) {
			return true
		}
	}
	return false
}
