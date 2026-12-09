package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

func TestEndPointsAndBaseStations(t *testing.T) {
	reg, err := registry.Open(filepath.Join(t.TempDir(), "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	srv := httptest.NewServer((&API{Reg: reg}).Handler())
	defer srv.Close()
	post := func(path, body string) int {
		r, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if c := post("/api/endpoints", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F"}`); c != 201 {
		t.Fatalf("create %d", c)
	}
	if c := post("/api/endpoints", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090a0b0c0d0e0f"}`); c != 400 {
		t.Fatalf("lower case key accepted: %d", c)
	}
	if c := post("/api/endpoints", `{"epEui":"02-00-00-00-00-00-00-02","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"z","preAttach":true}`); c != 400 {
		t.Fatalf("pre-attach without short address: %d", c)
	}
	if c := post("/api/endpoints", `{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F","colour":"red"}`); c != 400 {
		t.Fatalf("unknown field accepted: %d", c)
	}
	r, _ := http.Get(srv.URL + "/api/endpoints")
	var b strings.Builder
	buf := make([]byte, 4096)
	n, _ := r.Body.Read(buf)
	b.Write(buf[:n])
	r.Body.Close()
	if strings.Contains(b.String(), "0102030405") {
		t.Fatal("network key in the list")
	}
	_ = reg.AddBaseStation("70-B3-D5-9C-D0-00-09-E2", "pending", "")
	if c := post("/api/basestations/70-B3-D5-9C-D0-00-09-E2/accept", ""); c != 200 {
		t.Fatalf("accept %d", c)
	}
	if bs, _ := reg.BaseStation("70-B3-D5-9C-D0-00-09-E2"); bs.State != "enabled" {
		t.Fatal(bs.State)
	}
	if c := post("/api/basestations/70-B3-D5-9C-D0-00-09-E3/accept", ""); c != 404 {
		t.Fatalf("unknown base station %d", c)
	}
	req, _ := http.NewRequest("DELETE", srv.URL+"/api/endpoints/02-00-00-00-00-00-00-01", nil)
	if r, _ := http.DefaultClient.Do(req); r.StatusCode != 204 {
		t.Fatalf("delete %d", r.StatusCode)
	}
}

func TestDeleteBaseStationAndApplicationCenter(t *testing.T) {
	reg, err := registry.Open(filepath.Join(t.TempDir(), "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	srv := httptest.NewServer((&API{Reg: reg}).Handler())
	defer srv.Close()
	del := func(path string) int {
		req, _ := http.NewRequest("DELETE", srv.URL+path, nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		return r.StatusCode
	}
	_ = reg.AddBaseStation("02-00-00-00-00-00-0B-01", "enabled", "")
	if c := del("/api/basestations/02-00-00-00-00-00-0B-01"); c != 204 {
		t.Fatalf("delete base station %d", c)
	}
	if c := del("/api/basestations/02-00-00-00-00-00-0B-01"); c != 404 {
		t.Fatalf("delete twice %d", c)
	}
	_ = reg.AddApplicationCenter("02-00-00-00-00-00-0C-01", "ac", "")
	if err := reg.PutEndPoint(registry.EndPoint{EUI: "02-00-00-00-00-00-00-05", OwnerAC: "02-00-00-00-00-00-0C-01", Class: "a", NwkKey: "000102030405060708090A0B0C0D0E0F"}); err != nil {
		t.Fatal(err)
	}
	if c := del("/api/applicationcenters/02-00-00-00-00-00-0C-01"); c != 409 {
		t.Fatalf("AC with end-points: %d", c)
	}
	_ = reg.DeleteEndPoint("02-00-00-00-00-00-00-05")
	if c := del("/api/applicationcenters/02-00-00-00-00-00-0C-01"); c != 204 {
		t.Fatalf("delete AC %d", c)
	}
	if c := del("/api/applicationcenters/02-00-00-00-00-00-0C-01"); c != 404 {
		t.Fatalf("delete AC twice %d", c)
	}
}

func TestEmptyListsAreArrays(t *testing.T) {
	reg, err := registry.Open(filepath.Join(t.TempDir(), "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	srv := httptest.NewServer((&API{Reg: reg}).Handler())
	defer srv.Close()
	get := func(path string) string {
		r, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if ct := r.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s: Content-Type %q", path, ct)
		}
		return strings.TrimSpace(string(b))
	}
	for _, path := range []string{"/api/endpoints", "/api/basestations", "/api/applicationcenters", "/api/uplinks", "/api/downlinks"} {
		if got := get(path); got != "[]" {
			t.Errorf("%s: %q, want []", path, got)
		}
	}
	st := get("/api/status")
	if strings.Contains(st, "null") || !strings.Contains(st, `"connected": []`) || !strings.Contains(st, `"applicationCenters": []`) {
		t.Errorf("status: %s", st)
	}
}

func TestShortAddrIsHex(t *testing.T) {
	reg, err := registry.Open(filepath.Join(t.TempDir(), "sc.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	srv := httptest.NewServer((&API{Reg: reg}).Handler())
	defer srv.Close()
	r, err := http.Post(srv.URL+"/api/endpoints", "application/json", strings.NewReader(
		`{"epEui":"02-00-00-00-00-00-00-03","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"z","preAttach":true,"shAddr":"1A2B"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 201 || !strings.Contains(string(b), `"shAddr": "1A2B"`) {
		t.Errorf("%d %s", r.StatusCode, b)
	}
}
