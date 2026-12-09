package api

import (
	"bytes"
	"encoding/hex"
	"log/slog"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// OMS Specification Volume 2, Annex N.2.1, with the example key of the specification.
const (
	omsTelegram = "2E4493157856341233037A2A0020055923C95AAA26D1B2E7493B013EC4A6F6D3529B520EDFF0EA6DEFC99D6D69EBF3"
	omsKey      = "0102030405060708090A0B0C0D0E0F11"
)

func TestOMSDecoder(t *testing.T) {
	var logs bytes.Buffer
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	n, err := node.New(node.Config{DataDir: dir, Store: st, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&API{Node: n, Store: st}).Handler())
	t.Cleanup(srv.Close)
	base := srv.URL + "/api/"
	const ep = "02-00-00-00-00-00-00-07"

	// Checks on the settings.
	for _, body := range []string{
		`{"epEui":"` + ep + `","nwkKey":"000102030405060708090A0B0C0D0E0F","omsKey":"` + omsKey + `"}`,
		`{"epEui":"` + ep + `","nwkKey":"000102030405060708090A0B0C0D0E0F","decoder":"wmbus"}`,
		`{"epEui":"` + ep + `","nwkKey":"000102030405060708090A0B0C0D0E0F","decoder":"oms","omsKey":"0102"}`,
		`{"epEui":"` + ep + `","nwkKey":"000102030405060708090A0B0C0D0E0F","decoder":"oms","omsAddress":"1234-ELS-33-03"}`,
	} {
		if code, b := do(t, "POST", base+"endpoints", "", body); code != 400 {
			t.Fatalf("%s: %d %s", body, code, b)
		}
	}

	// An end-point with the OMS decoder: the key is stored, never shown.
	code, body := do(t, "POST", base+"endpoints", "", `{"epEui":"`+ep+`","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"z",`+
		`"preAttach":true,"shAddr":"0007","decoder":"oms","omsKey":"`+strings.ToLower(omsKey)+`"}`)
	if code != 201 || !strings.Contains(body, `"decoder": "oms"`) || !strings.Contains(body, `"omsKeySet": true`) {
		t.Fatalf("%d %s", code, body)
	}
	for _, path := range []string{"endpoints", "endpoints/" + ep} {
		if _, b := do(t, "GET", base+path, "", ""); strings.Contains(strings.ToUpper(b), omsKey) || !strings.Contains(b, `"omsKeySet": true`) {
			t.Fatalf("%s: %s", path, b)
		}
	}

	// Its uplinks are decoded.
	data, _ := hex.DecodeString(omsTelegram)
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000007), "packetCnt": uint64(1), "userData": data, "baseStations": []any{}})
	ups, _ := st.Uplinks(ep, 1)
	if len(ups) != 1 || !strings.Contains(string(ups[0].Values), `"volume":28504.27`) || !strings.Contains(string(ups[0].Values), `"address":"12345678-1593-33-03"`) {
		t.Fatalf("%+v", ups)
	}

	// A replace without decoder keeps it, as passport imports and legacy MQTT do.
	if code, b := do(t, "POST", base+"endpoints", "", `{"epEui":"`+ep+`","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"z","preAttach":true,"shAddr":"0007","name":"meter"}`); code != 201 || !strings.Contains(b, `"omsKeySet": true`) {
		t.Fatalf("%d %s", code, b)
	}

	// A wrong key: the uplink keeps the reason.
	if code, b := do(t, "PUT", base+"endpoints/"+ep+"/decoder", "", `{"decoder":"oms","omsKey":"000102030405060708090A0B0C0D0E0F"}`); code != 200 {
		t.Fatalf("%d %s", code, b)
	}
	n.Uplink("lab", map[string]any{"epEui": uint64(0x0200000000000007), "packetCnt": uint64(2), "userData": data, "baseStations": []any{}})
	if ups, _ := st.Uplinks(ep, 1); len(ups) != 1 || !strings.Contains(ups[0].DecodeError, "wrong key") {
		t.Fatalf("%+v", ups)
	}

	// Try a payload with the key of the end-point, or with another one.
	if code, b := do(t, "POST", base+"oms/decode", "", `{"payload":"`+omsTelegram+`","epEui":"`+ep+`"}`); code != 422 || !strings.Contains(b, "wrong key") {
		t.Fatalf("%d %s", code, b)
	}
	code, body = do(t, "POST", base+"oms/decode", "", `{"payload":"`+omsTelegram+`","omsKey":"`+omsKey+`"}`)
	if code != 200 || !strings.Contains(body, `"volume": 28504.27`) || !strings.Contains(body, `"unit": "m3"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do(t, "PUT", base+"endpoints/02-00-00-00-00-00-00-99/decoder", "", `{"decoder":"oms"}`); code != 404 {
		t.Fatal(code)
	}

	// Removing the decoder.
	if code, b := do(t, "PUT", base+"endpoints/"+ep+"/decoder", "", `{"decoder":""}`); code != 200 || strings.Contains(b, "omsKeySet") {
		t.Fatalf("%d %s", code, b)
	}
	if _, err := st.Decoder(ep); err == nil {
		t.Fatal("decoder not removed")
	}
	if strings.Contains(strings.ToUpper(logs.String()), omsKey) || strings.Contains(logs.String(), "000102030405060708090A0B0C0D0E0F") {
		t.Fatal("a key is in the log")
	}
}
