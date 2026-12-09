package node

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/scclient"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

func record(fields string) *passport.Record {
	dec := json.NewDecoder(strings.NewReader(fields))
	dec.UseNumber()
	var f map[string]any
	_ = dec.Decode(&f)
	eui, _ := f["epEui"].(string)
	return &passport.Record{EpEUI: eui, Fields: f, Keys: passport.Keys{NwkKey: "0123456789ABCDEF0123456789ABCDEF"}}
}

func TestEndPointOfClassC(t *testing.T) {
	rec := record(`{"epEui":"70-B3-D5-67-70-00-00-01","epClass":"c","profile":"eu868","protocolDescriptor":"acme.x","shAddr":"1A2B",
		"syncUphold":4,"startIdxC":2,"densityC":true,"dlUlp":true,"blueprint":{"a":1},"encKeys":"x.y.z","keyId":"k","epMeta":{"room":"1"}}`)
	ep, err := EndPointOf(rec, nil)
	if err != nil {
		t.Fatal(err)
	}
	v := scclient.RegValues(ep)
	if v["profile"] != "eu868" || v["syncUphold"] != int64(4) || v["startIdxC"] != int64(2) || v["densityC"] != true || v["dlUlp"] != true {
		t.Fatalf("%v", v)
	}
	if _, ok := v["shAddr"]; ok {
		t.Error("shAddr goes to reg only with preAttach")
	}
	for _, k := range []string{"blueprint", "keyId", "epMeta", "protocolDescriptor", "appKey", "encKeys"} {
		if _, ok := v[k]; ok {
			t.Errorf("%s stays in the AC", k)
		}
	}
	if v["preAttach"] != false || v["attachCnt"] != uint64(0) || v["syncBurst"] != false {
		t.Fatalf("defaults: %v", v)
	}
	if strings.Contains(string(ep.Passport), "encKeys") || !strings.Contains(string(ep.Passport), "blueprint") {
		t.Fatal(string(ep.Passport))
	}
}

func TestEndPointOfPreAttachAndCounters(t *testing.T) {
	sh := idt.ShortAddr(1)
	old := &store.EndPoint{Name: "kept", AttachCnt: 3, PacketCnt: 9, ShAddr: &sh}
	rec := record(`{"epEui":"70-B3-D5-67-70-00-00-01","epClass":"a","profile":"p","protocolDescriptor":"acme.x","shAddr":"0001","preAttach":true,"attachCnt":5}`)
	ep, err := EndPointOf(rec, old)
	if err != nil {
		t.Fatal(err)
	}
	v := scclient.RegValues(ep)
	if v["shAddr"] != uint64(1) || ep.Name != "kept" || ep.AttachCnt != 5 || ep.PacketCnt != 9 {
		t.Fatalf("%+v %v", ep, v)
	}
	// Class a takes no syncUphold, a class b end-point needs a whole number.
	if ep, _ := EndPointOf(record(`{"epEui":"70-B3-D5-67-70-00-00-01","epClass":"a","shAddr":"0001","syncUphold":2}`), nil); ep.RegExtra != nil {
		t.Fatalf("%v", ep.RegExtra)
	}
	if _, err := EndPointOf(record(`{"epEui":"70-B3-D5-67-70-00-00-01","epClass":"b","shAddr":"0001","syncUphold":2.5}`), nil); err == nil {
		t.Fatal("2.5 is not a whole number")
	}
	if _, err := EndPointOf(record(`{"epEui":"70-B3-D5-67-70-00-00-01","epClass":"a","shAddr":"0001","attachCnt":16777216}`), nil); err == nil {
		t.Fatal("attachCnt above 24 bits")
	}
}
