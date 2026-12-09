package registry

import (
	"testing"
	"time"
)

// The buffer of an offline AC keeps its uplinks up to buffer_age and buffer_max. Older
// ones and the oldest beyond the limit are dropped and counted, uplinks of end-points of
// another AC stay.
func TestBufferLimits(t *testing.T) {
	r := open(t)
	const ac, other = "02-00-00-00-00-00-00-C1", "02-00-00-00-00-00-00-C2"
	mine, theirs := "02-00-00-00-00-00-00-01", "02-00-00-00-00-00-00-02"
	for eui, owner := range map[string]string{mine: ac, theirs: other} {
		if err := r.PutEndPoint(EndPoint{EUI: eui, OwnerAC: owner, Class: "z", NwkKey: testKey, AttachCnt: -1, LastPacketCnt: -1}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	store := func(eui string, cnt int64, at time.Time) {
		t.Helper()
		if _, err := r.StoreUplink(Uplink{EPEui: eui, PacketCnt: cnt, RxNs: at.UnixNano(), Payload: "01"}); err != nil {
			t.Fatal(err)
		}
	}
	store(mine, 1, now.Add(-2*time.Hour)) // older than the age limit
	for cnt := int64(2); cnt <= 6; cnt++ {
		store(mine, cnt, now)
	}
	store(theirs, 1, now.Add(-2*time.Hour))

	l, dropped, err := r.UndeliveredUplinks(ac, time.Hour, 3, 0)
	if err != nil {
		t.Fatal(err)
	}
	if dropped != 3 || len(l) != 3 || l[0].PacketCnt != 4 || l[2].PacketCnt != 6 {
		t.Fatalf("dropped %d, kept %+v", dropped, l)
	}
	if l, dropped, _ = r.UndeliveredUplinks(ac, time.Hour, 3, 2); dropped != 0 || len(l) != 2 || l[0].PacketCnt != 4 {
		t.Fatalf("second call, fetch 2: dropped %d, kept %+v", dropped, l)
	}
	if l, _, _ := r.UndeliveredUplinks(other, 24*time.Hour, 10, 0); len(l) != 1 || l[0].EPEui != theirs {
		t.Fatalf("other AC: %+v", l)
	}
}
