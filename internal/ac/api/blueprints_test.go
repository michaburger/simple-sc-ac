package api

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/node"
)

func fakeEngine(t *testing.T) *blueprint.Engine {
	t.Helper()
	src, err := os.ReadFile("../blueprint/testdata/fake-engine.js")
	if err != nil {
		t.Fatal(err)
	}
	e, err := blueprint.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

const testBP = `{"version":"1.0","typeEui":"70abc5c1f000a123","meta":{"name":"Test sensor","vendor":"Acme"},"calibration":{"scale":2}}`

func TestBlueprints(t *testing.T) {
	srv, st, n := newAC(t, node.Config{Blueprints: fakeEngine(t)})
	base := srv.URL + "/api/"

	if code, body := do(t, "POST", base+"blueprints", "", `{"version":"1.0"}`); code != 400 || !strings.Contains(body, "no typeEui") {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := do(t, "POST", base+"blueprints", "", `{"typeEui":"x","oops"`); code != 400 {
		t.Fatalf("%d %s", code, body)
	}
	code, body := do(t, "POST", base+"blueprints", "", testBP)
	if code != 201 || !strings.Contains(body, `"typeEui": "70ABC5C1F000A123"`) || !strings.Contains(body, `"validated": true`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := do(t, "GET", base+"blueprints", "", ""); code != 200 || !strings.Contains(body, "Test sensor") {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := do(t, "GET", base+"blueprints/70abc5c1f000a123", "", ""); code != 200 || body != testBP {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, "POST", base+"blueprints/70ABC5C1F000A123/decode", "", `{"format":0,"payload":"15 00"}`)
	if code != 200 || !strings.Contains(body, `"first": 42`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do(t, "POST", base+"blueprints/70ABC5C1F000A123/decode", "", `{"format":3,"payload":"15"}`); code != 422 {
		t.Fatal(code)
	}

	// An end-point with the blueprint: its uplinks are decoded.
	if code, body := do(t, "POST", base+"endpoints", "", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F","blueprint":"70ABC5C1F000A999"}`); code != 400 {
		t.Fatalf("unknown blueprint: %d %s", code, body)
	}
	if code, body := do(t, "POST", base+"endpoints", "", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F","blueprint":"70ABC5C1F000A123"}`); code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000001), "packetCnt": uint64(1), "format": uint64(0), "userData": []byte{0x10}, "baseStations": []any{}})
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000001), "packetCnt": uint64(2), "format": uint64(7), "userData": []byte{0x10}, "baseStations": []any{}})
	ups, _ := st.Uplinks("", 10)
	if len(ups) != 2 || ups[0].DecodeError == "" || string(ups[1].Values) != `{"first":32}` {
		t.Fatalf("%+v", ups)
	}

	if code, _ := do(t, "PUT", base+"endpoints/02-00-00-00-00-00-00-01/blueprint", "", `{"blueprint":""}`); code != 200 {
		t.Fatal(code)
	}
	if e, _ := st.EndPoint("02-00-00-00-00-00-00-01"); e.Blueprint != "" {
		t.Fatal(e.Blueprint)
	}
	if code, _ := do(t, "DELETE", base+"blueprints/70ABC5C1F000A123", "", ""); code != 204 {
		t.Fatal(code)
	}
}

func TestPassportCarriesBlueprint(t *testing.T) {
	srv, st, n := newAC(t, node.Config{Blueprints: fakeEngine(t), AllowPlaintextKeys: true, AllowUnsigned: true})
	var bp any
	_ = json.Unmarshal([]byte(testBP), &bp)
	doc, _ := json.Marshal(map[string]any{"version": "1.0", "epTypes": []any{
		map[string]any{"epClass": "a", "profile": "eu1", "protocolDescriptor": "mioty.blueprint", "blueprint": bp,
			"calib":  map[string]any{"scale": 3},
			"epInfo": []any{map[string]any{"epEui": "02-00-00-00-00-00-00-05", "shAddr": "0005", "nwkKey": "000102030405060708090A0B0C0D0E0F"}}},
		map[string]any{"epClass": "a", "profile": "eu1", "protocolDescriptor": "mioty.blueprint", "blueprint": map[string]any{"version": "1.0"},
			"epInfo": []any{map[string]any{"epEui": "02-00-00-00-00-00-00-06", "shAddr": "0006", "nwkKey": "000102030405060708090A0B0C0D0E0F"}}},
	}})
	code, body := do(t, "POST", srv.URL+"/api/passports", "", string(doc))
	if code != 200 || !strings.Contains(body, `"accepted": 2`) || !strings.Contains(body, "blueprint not registered") {
		t.Fatalf("%d %s", code, body)
	}
	if e, _ := st.EndPoint("02-00-00-00-00-00-00-05"); e.Blueprint != "70ABC5C1F000A123" {
		t.Fatalf("%+v", e)
	}
	if b, err := st.Blueprint("70ABC5C1F000A123"); err != nil || b.Source != "passport" {
		t.Fatalf("%+v %v", b, err)
	}
	if e, _ := st.EndPoint("02-00-00-00-00-00-00-06"); e.Blueprint != "" {
		t.Fatalf("%+v", e)
	}
	// The calibration of the passport replaces the one of the blueprint.
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000005), "packetCnt": uint64(1), "userData": []byte{0x10}, "baseStations": []any{}})
	if ups, _ := st.Uplinks("", 1); len(ups) != 1 || string(ups[0].Values) != `{"first":48}` {
		t.Fatalf("%+v", ups)
	}
}

// After a blueprint is replaced, the stored uplinks are decoded again on request.
func TestRedecodeBlueprint(t *testing.T) {
	srv, st, n := newAC(t, node.Config{Blueprints: fakeEngine(t)})
	base := srv.URL + "/api/"
	if code, body := do(t, "POST", base+"blueprints", "", testBP); code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := do(t, "POST", base+"endpoints", "", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F","blueprint":"70ABC5C1F000A123"}`); code != 201 {
		t.Fatalf("%d %s", code, body)
	}
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000001), "packetCnt": uint64(1), "format": uint64(0), "userData": []byte{0x10}, "baseStations": []any{}})
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000001), "packetCnt": uint64(2), "format": uint64(7), "userData": []byte{0x10}, "baseStations": []any{}})
	if ups, _ := st.Uplinks("", 10); string(ups[1].Values) != `{"first":32}` {
		t.Fatalf("%+v", ups)
	}
	newBP := strings.Replace(testBP, `"scale":2`, `"scale":5`, 1)
	if code, body := do(t, "POST", base+"blueprints", "", newBP); code != 201 || !strings.Contains(body, `"replaced": true`) {
		t.Fatalf("%d %s", code, body)
	}
	if ups, _ := st.Uplinks("", 10); string(ups[1].Values) != `{"first":32}` {
		t.Fatalf("stored values change only on request: %+v", ups)
	}
	code, body := do(t, "POST", base+"blueprints/70abc5c1f000a123/redecode", "", "")
	if code != 200 || !strings.Contains(body, `"endPoints": 1`) || !strings.Contains(body, `"decoded": 1`) || !strings.Contains(body, `"failed": 1`) {
		t.Fatalf("%d %s", code, body)
	}
	ups, _ := st.Uplinks("", 10)
	if string(ups[1].Values) != `{"first":80}` || ups[0].DecodeError == "" {
		t.Fatalf("%+v", ups)
	}
	if code, _ := do(t, "POST", base+"blueprints/70ABC5C1F000A999/redecode", "", ""); code != 404 {
		t.Fatal(code)
	}
	srv2, _, _ := newAC(t, node.Config{})
	if code, _ := do(t, "POST", srv2.URL+"/api/blueprints/70ABC5C1F000A123/redecode", "", ""); code != 501 {
		t.Fatal(code)
	}
}
