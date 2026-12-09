package api

import (
	"encoding/json"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/sc/bssci"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	builtin "github.com/michaburger/simple-sc-ac/schemas"
)

// Counter reset and the diagnostic fields of an end-point.
func TestResetPacketCounter(t *testing.T) {
	reg, err := registry.Open(filepath.Join(t.TempDir(), "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	set, err := schema.Load(builtin.FS)
	if err != nil {
		t.Fatal(err)
	}
	b, err := bssci.New(bssci.Config{Schemas: set, Registry: reg, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&API{Reg: reg, BSSCI: b}).Handler())
	defer srv.Close()
	sh := idt.ShortAddr(0x0102)
	const eui = "02-00-00-00-00-00-00-07"
	if err := reg.PutEndPoint(registry.EndPoint{EUI: eui, Class: "z", NwkKey: "000102030405060708090A0B0C0D0E0F", ShAddr: &sh, PreAttach: true, LastPacketCnt: 41}); err != nil {
		t.Fatal(err)
	}
	r, err := http.Post(srv.URL+"/api/endpoints/"+eui+"/reset-packet-counter", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	var ep map[string]any
	_ = json.NewDecoder(r.Body).Decode(&ep)
	r.Body.Close()
	if r.StatusCode != 200 || ep["lastPacketCnt"] != float64(-1) {
		t.Fatalf("reset: %d %v", r.StatusCode, ep)
	}
	for _, k := range []string{"uplinksDroppedDetached", "uplinksDroppedReplay", "attPrpAt", "lastUplinkAt"} {
		if _, ok := ep[k]; !ok {
			t.Errorf("field %s missing", k)
		}
	}
	r, _ = http.Post(srv.URL+"/api/endpoints/02-00-00-00-00-00-00-08/reset-packet-counter", "application/json", nil)
	r.Body.Close()
	if r.StatusCode != 404 {
		t.Fatalf("unknown end-point: %d", r.StatusCode)
	}

	// the reception diagnostics of a base station
	if err := reg.AddBaseStation("02-00-00-00-00-00-00-B1", "enabled", ""); err != nil {
		t.Fatal(err)
	}
	r, err = http.Get(srv.URL + "/api/basestations")
	if err != nil {
		t.Fatal(err)
	}
	var bsl []map[string]any
	_ = json.NewDecoder(r.Body).Decode(&bsl)
	r.Body.Close()
	if len(bsl) != 1 || bsl[0]["bsEui"] != "02-00-00-00-00-00-00-B1" || bsl[0]["eqSnrConstant"] != false {
		t.Fatalf("base stations: %v", bsl)
	}
}
