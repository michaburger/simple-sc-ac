package store

import (
	"errors"
	"testing"
	"time"
)

// An uplink releases the oldest downlink that was held when the uplink arrived, and two
// uplinks never release the same downlink.
func TestClaimHeldDownlink(t *testing.T) {
	s := open(t)
	const ep = "02-00-00-00-00-00-00-01"
	if err := s.PutEndPoint(EndPoint{EUI: ep, NwkKey: "000102030405060708090A0B0C0D0E0F", Class: "a"}); err != nil {
		t.Fatal(err)
	}
	add := func() int64 {
		t.Helper()
		id, err := s.AddDownlink(ep, "held", DownlinkRequest{UserData: []string{"01"}}, "")
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first, second := add(), add()
	time.Sleep(20 * time.Millisecond) // the clock of Windows has coarse ticks
	at := time.Now().UnixNano()
	later := add()

	d, err := s.ClaimHeldDownlink(ep, at)
	if err != nil || d.ID != first || d.State != "pending" {
		t.Fatalf("first claim: %+v %v", d, err)
	}
	if d, err = s.ClaimHeldDownlink(ep, at); err != nil || d.ID != second {
		t.Fatalf("second claim: %+v %v", d, err)
	}
	if d, err = s.ClaimHeldDownlink(ep, at); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a downlink held after the uplink was released: %+v %v", d, err)
	}
	if d, err := s.Downlink(later); err != nil || d.State != "held" {
		t.Fatalf("later downlink: %+v %v", d, err)
	}
}
