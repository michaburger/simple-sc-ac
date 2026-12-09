package store

import (
	"encoding/json"
	"testing"
)

// Receptions added to a stored uplink keep the exact nanosecond times of the ones
// already there.
func TestAddReceptionsKeepsTimes(t *testing.T) {
	s := open(t)
	const ep = "02-00-00-00-00-00-00-01"
	first := map[string]any{"bsEui": "02-00-00-00-00-00-0B-01", "rxTime": uint64(1765300000123456789)}
	if _, _, err := s.AddUplink(Uplink{SC: "a", EPEui: ep, PacketCnt: 1, Receptions: []map[string]any{first}}); err != nil {
		t.Fatal(err)
	}
	second := map[string]any{"bsEui": "02-00-00-00-00-00-0B-02", "rxTime": uint64(1765300000123456999)}
	if err := s.AddReceptions(ep, 1, []map[string]any{first, second}); err != nil {
		t.Fatal(err)
	}
	ul, err := s.Uplinks(ep, 1)
	if err != nil || len(ul) != 1 || len(ul[0].Receptions) != 2 {
		t.Fatalf("%+v %v", ul, err)
	}
	if got := ul[0].Receptions[0]["rxTime"]; got != json.Number("1765300000123456789") {
		t.Fatalf("rxTime %v", got)
	}
}
