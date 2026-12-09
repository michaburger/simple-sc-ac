package node

import (
	"reflect"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// The optional fields of a downlink request reach the Service Center, and only when set.
func TestDownlinkValues(t *testing.T) {
	format, prio := uint8(3), 0.5
	v := downlinkValues(testEP, 7, store.DownlinkRequest{UserData: []string{"A1", "A2"}, PacketCnt: []uint64{4, 5},
		Format: &format, Prio: &prio, BSEui: "02-00-00-00-00-00-00-B1", ResponseExp: true, ResponsePrio: true, DlWindReq: true, ExpOnly: true})
	want := map[string]any{
		"epEui": uint64(0x0200000000000031), "queId": uint64(7), "cntDepend": true,
		"userData": []any{[]byte{0xa1}, []byte{0xa2}}, "packetCnt": []any{uint64(4), uint64(5)},
		"format": uint64(3), "prio": 0.5, "bsEui": uint64(0x02000000000000B1),
		"responseExp": true, "responsePrio": true, "dlWindReq": true, "expOnly": true,
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("all fields:\n got %#v\nwant %#v", v, want)
	}

	v = downlinkValues(testEP, 8, store.DownlinkRequest{UserData: []string{"01"}})
	want = map[string]any{"epEui": uint64(0x0200000000000031), "queId": uint64(8), "cntDepend": false, "userData": []any{[]byte{0x01}}}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("no options:\n got %#v\nwant %#v", v, want)
	}
}

// A result "invalid" is stored as the state, a result for an unknown queue ID or for
// another end-point changes nothing, and dlRxStcs is stored as a report.
func TestDownlinkResultAndReports(t *testing.T) {
	n, st := newTestNode(t)
	addTestEP(t, n, testEP, "a")
	id, err := st.AddDownlink(testEP, "queued", store.DownlinkRequest{UserData: []string{"01"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	other := uint64(0x0200000000000032)
	n.Downlink("lab", "dlDataRes", map[string]any{"epEui": other, "queId": uint64(id), "result": "sent"})
	n.Downlink("lab", "dlDataRes", map[string]any{"epEui": uint64(0x0200000000000031), "queId": uint64(id + 100), "result": "sent"})
	if d, _ := st.Downlink(id); d.State != "queued" {
		t.Fatalf("after foreign results: %s", d.State)
	}
	n.Downlink("lab", "dlDataRes", map[string]any{"epEui": uint64(0x0200000000000031), "queId": uint64(id), "result": "invalid"})
	if d, _ := st.Downlink(id); d.State != "invalid" || d.Result["result"] != "invalid" {
		t.Fatalf("invalid: %+v", d)
	}

	n.Downlink("lab", "dlRxStcs", map[string]any{"epEui": uint64(0x0200000000000031)})
	l, err := st.DLReports(testEP, 10)
	if err != nil || len(l) != 1 || l[0].Command != "dlRxStcs" || l[0].SC != "lab" || l[0].Report["epEui"] != testEP {
		t.Fatalf("reports %+v %v", l, err)
	}
	if d, _ := st.Downlink(id); d.State != "invalid" {
		t.Fatalf("a report changed the downlink: %s", d.State)
	}
}
