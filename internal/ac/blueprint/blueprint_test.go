package blueprint

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fake(t *testing.T) *Engine {
	t.Helper()
	src, err := os.ReadFile("testdata/fake-engine.js")
	if err != nil {
		t.Fatal(err)
	}
	e, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestFakeEngine(t *testing.T) {
	e := fake(t)
	if e.Version != "fake" {
		t.Fatal(e.Version)
	}
	v, err := e.Validate([]byte(`{"version":"1.0"}`))
	if err != nil || v.OK || len(v.Findings) != 1 || v.Findings[0].Path != "/typeEui" {
		t.Fatalf("%+v %v", v, err)
	}
	bp := json.RawMessage(`{"typeEui":"70abc5c1f000a123","calibration":{"scale":2}}`)
	d, err := e.Decode(bp, "uplink", 0, []byte{0x15, 0x00}, nil)
	if err != nil || !d.OK || d.Values["first"].(json.Number).String() != "42" {
		t.Fatalf("%+v %v", d, err)
	}
	d, _ = e.Decode(bp, "uplink", 0, []byte{0x15}, json.RawMessage(`{"scale":3}`))
	if d.Values["first"].(json.Number).String() != "63" {
		t.Fatalf("calibration of the end-point wins: %+v", d)
	}
	if _, err := e.Decode(bp, "uplink", 5, []byte{1}, nil); err == nil || !strings.Contains(err.Error(), "No uplink format with id 5") {
		t.Fatal(err)
	}
	e.Timeout = 100 * time.Millisecond
	if _, err := e.Decode(bp, "uplink", 99, []byte{1}, nil); err == nil {
		t.Fatal("an endless blueprint is stopped")
	}
	if _, err := e.Decode(bp, "uplink", 0, []byte{7}, nil); err != nil {
		t.Fatalf("the engine works again after a stop: %v", err)
	}
	if eui, err := TypeEUI(bp); err != nil || eui != "70ABC5C1F000A123" {
		t.Fatal(eui, err)
	}
}

func TestLoadErrors(t *testing.T) {
	for name, src := range map[string]string{
		"syntax":         "var x = ;",
		"no object":      "var y = 1;",
		"no decodeHex":   "var MiotyALB = {validate: function(){}, runSelfTest: function(){ return {pass:true} }};",
		"self-test fail": "var MiotyALB = {validate: function(){}, decodeHex: function(){}, runSelfTest: function(){ return {pass:false, failures:['x']} }};",
	} {
		if _, err := Load([]byte(src)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

// The real engine, if it is there: set BLUEPRINT_ENGINE to its file. The self-test vector
// of the engine is the worked example of the specification.
func TestRealEngine(t *testing.T) {
	file := os.Getenv("BLUEPRINT_ENGINE")
	if file == "" {
		file = filepath.Join("..", "..", "..", "..", "mioty-blueprint-creator", "validator", "core", "dist", "alb-core.js")
	}
	src, err := os.ReadFile(file)
	if err != nil {
		t.Skip("blueprint engine not found, set BLUEPRINT_ENGINE")
	}
	e, err := Load(src)
	if err != nil {
		t.Fatal(err)
	}
	var vec struct {
		Blueprint json.RawMessage `json:"blueprint"`
		Payload   string          `json:"payload"`
		Expected  map[string]any  `json:"expected"`
	}
	e.mu.Lock()
	js, _ := e.strfy(nil, e.api.Get("selfTestVector"))
	e.mu.Unlock()
	if err := json.Unmarshal([]byte(js.String()), &vec); err != nil {
		t.Fatal(err)
	}
	v, err := e.Validate(vec.Blueprint)
	if err != nil || !v.OK {
		t.Fatalf("%+v %v", v, err)
	}
	payload, err := hex.DecodeString(strings.ReplaceAll(vec.Payload, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("engine %s, payload %X", e.Version, payload)
	d, err := e.Decode(vec.Blueprint, "uplink", 0, payload, nil)
	if err != nil || !d.OK {
		t.Fatalf("%+v %v", d, err)
	}
	for k, want := range vec.Expected {
		if got, ok := d.Values[k]; !ok || math.Abs(number(got)-number(want)) > 1e-9 {
			t.Errorf("%s: %v, want %v", k, got, want)
		}
	}
}

func number(v any) float64 {
	f, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
	return f
}
