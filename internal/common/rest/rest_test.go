package rest

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type Inner struct {
	Names []string `json:"names"`
	Opt   []int    `json:"opt,omitempty"`
}

type outer struct {
	Inner
	List   []Inner         `json:"list"`
	Ptr    *Inner          `json:"ptr"`
	Map    map[string]any  `json:"map"`
	NilMap map[string]any  `json:"nilMap"`
	Raw    json.RawMessage `json:"raw"`
	Bytes  []byte          `json:"bytes"`
	At     time.Time       `json:"at"`
	hidden []int
}

func TestEmptyLists(t *testing.T) {
	v := outer{List: []Inner{{}}, Ptr: &Inner{}, Map: map[string]any{"a": []any(nil), "b": map[string]any{"c": []string(nil)}}, hidden: []int{1}}
	b, err := json.Marshal(EmptyLists(v))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"names":[],"list":[{"names":[]}],"ptr":{"names":[]},"map":{"a":[],"b":{"c":[]}},"nilMap":null,"raw":null,"bytes":null,"at":"0001-01-01T00:00:00Z"}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	if v.Names != nil || v.Ptr.Names != nil || v.Map["a"].([]any) != nil {
		t.Error("the value given was changed")
	}
	if got, _ := json.Marshal(EmptyLists([]Inner(nil))); string(got) != "[]" {
		t.Errorf("top-level nil slice: %s", got)
	}
	if EmptyLists(nil) != nil {
		t.Error("nil")
	}
}

func TestReply(t *testing.T) {
	w := httptest.NewRecorder()
	Fail(w, 404, errors.New("no such thing"))
	if w.Code != 404 || w.Header().Get("Content-Type") != "application/json; charset=utf-8" || !strings.Contains(w.Body.String(), `"error": "no such thing"`) {
		t.Errorf("%d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
}
