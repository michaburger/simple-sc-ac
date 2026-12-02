package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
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
