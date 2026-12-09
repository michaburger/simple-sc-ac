package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestManufacturerKeys(t *testing.T) {
	s := open(t)
	if err := s.AddManufacturerKey(ManufacturerKey{Name: "acme", Kind: "key", PEM: "pem-a"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddManufacturerKey(ManufacturerKey{Name: "acme", Kind: "key", PEM: "pem-b"}); !errors.Is(err, ErrExists) {
		t.Fatalf("same name again: %v", err)
	}
	if err := s.AddManufacturerKey(ManufacturerKey{Name: "x", Kind: "other", PEM: "p"}); err == nil {
		t.Fatal("unknown kind is refused by the database")
	}
	if err := s.AddManufacturerKey(ManufacturerKey{Name: "root", Kind: "anchor", PEM: "pem-r"}); err != nil {
		t.Fatal(err)
	}
	keys, err := s.ManufacturerKeys()
	if err != nil || len(keys) != 2 || keys[0].Name != "acme" || keys[0].PEM != "pem-a" || keys[1].Kind != "anchor" || keys[0].Created.IsZero() {
		t.Fatalf("%+v %v", keys, err)
	}
	if err := s.DeleteManufacturerKey("acme"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteManufacturerKey("acme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

func TestPassportIATNeverMovesBack(t *testing.T) {
	s := open(t)
	eui := "70-B3-D5-67-12-34-56-78"
	if _, ok, err := s.PassportIAT(eui); ok || err != nil {
		t.Fatalf("empty store: %v %v", ok, err)
	}
	t1 := time.Date(2026, 11, 1, 12, 0, 0, 500, time.UTC)
	for _, set := range []time.Time{t1, t1.Add(-time.Hour)} {
		if err := s.SetPassportIAT(eui, set); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := s.PassportIAT(eui)
	if err != nil || !ok || !got.Equal(t1) {
		t.Fatalf("got %v %v %v, want %v", got, ok, err, t1)
	}
	if err := s.SetPassportIAT(eui, t1.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.PassportIAT(eui); !got.Equal(t1.Add(time.Second)) {
		t.Fatalf("newer iat not stored: %v", got)
	}
}

func TestPassportKeysAndImports(t *testing.T) {
	s := open(t)
	if err := s.AddPassportKey(PassportKey{KID: "1", Alg: "A256KW", Material: "00"}); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPassportKey(PassportKey{KID: "1", Alg: "A256KW", Material: "11"}); !errors.Is(err, ErrExists) {
		t.Fatalf("same kid again: %v", err)
	}
	if err := s.AddPassportKey(PassportKey{KID: "2", Alg: "A128KW", Material: "11"}); err == nil {
		t.Fatal("unknown alg is refused by the database")
	}
	if ks, _ := s.PassportKeys(); len(ks) != 1 || ks[0].Material != "00" {
		t.Fatalf("%+v", ks)
	}
	if err := s.DeletePassportKey("1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePassportKey("1"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	id, err := s.AddPassportImport(PassportImport{Name: "a.json", Accepted: 2, Rejected: 1, Report: []byte(`{"x":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	l, _ := s.PassportImports(10)
	if len(l) != 1 || l[0].ID != id || l[0].Report != nil {
		t.Fatalf("%+v", l)
	}
	p, err := s.PassportImportByID(id)
	if err != nil || string(p.Report) != `{"x":1}` || p.Accepted != 2 {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestEndPointPassportFields(t *testing.T) {
	s := open(t)
	sh := idt.ShortAddr(0x1234)
	e := EndPoint{EUI: "70-B3-D5-67-70-00-00-01", Class: "c", NwkKey: "0123456789ABCDEF0123456789ABCDEF", ShAddr: &sh,
		Profile: "eu1", RegExtra: map[string]any{"syncUphold": 4, "densityC": true}, AppKey: "FEDCBA9876543210FEDCBA9876543210",
		Source: "passport", ProtocolDescriptor: "mioty.blueprint", Passport: []byte(`{"epClass":"c"}`)}
	if err := s.PutEndPoint(e); err != nil {
		t.Fatal(err)
	}
	got, err := s.EndPoint(e.EUI)
	if err != nil {
		t.Fatal(err)
	}
	if got.Profile != "eu1" || got.AppKey != e.AppKey || got.Source != "passport" || string(got.Passport) != `{"epClass":"c"}` ||
		got.RegExtra["densityC"] != true || got.RegExtra["syncUphold"].(json.Number).String() != "4" {
		t.Fatalf("%+v", got)
	}
	e.AppKey = "nothex"
	if err := s.PutEndPoint(e); err == nil {
		t.Fatal("a bad appKey is refused")
	}
	m := EndPoint{EUI: "70-B3-D5-67-70-00-00-02", Class: "a", NwkKey: "0123456789ABCDEF0123456789ABCDEF"}
	if err := s.PutEndPoint(m); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.EndPoint(m.EUI); got.Source != "manual" || got.RegExtra != nil {
		t.Fatalf("%+v", got)
	}
}

func TestBlueprintsAndDecoded(t *testing.T) {
	s := open(t)
	if err := s.PutBlueprint(Blueprint{TypeEUI: "70ABC5C1F000A123", JSON: `{"a":1}`}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutBlueprint(Blueprint{TypeEUI: "70ABC5C1F000A123", JSON: `{"a":2}`, Source: "passport"}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Blueprint("70ABC5C1F000A123")
	if err != nil || b.JSON != `{"a":2}` || b.Source != "passport" {
		t.Fatalf("%+v %v", b, err)
	}
	if l, _ := s.Blueprints(); len(l) != 1 {
		t.Fatal(l)
	}
	if err := s.DeleteBlueprint("70ABC5C1F000A123"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Blueprint("70ABC5C1F000A123"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}

	id, fresh, err := s.AddUplinkID(Uplink{SC: "lab", EPEui: "02-00-00-00-00-00-00-01", PacketCnt: 1, RxNs: 5, Payload: "01"})
	if err != nil || !fresh || id == 0 {
		t.Fatal(id, fresh, err)
	}
	if err := s.SetDecoded(id, `{"t":21.5}`, ""); err != nil {
		t.Fatal(err)
	}
	ups, _ := s.Uplinks("", 10)
	if len(ups) != 1 || string(ups[0].Values) != `{"t":21.5}` {
		t.Fatalf("%+v", ups)
	}
}
