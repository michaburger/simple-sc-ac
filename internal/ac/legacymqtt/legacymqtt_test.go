package legacymqtt

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

func TestUplinkPayload(t *testing.T) {
	ev := node.UplinkEvent{
		EndPoint: store.EndPoint{EUI: "02-00-00-00-00-00-00-01"},
		Msg: map[string]any{"packetCnt": uint64(12), "format": uint64(0), "userData": []byte{0x01, 0xFF}, "dlOpen": true,
			"baseStations": []any{map[string]any{"bsEui": uint64(0xFFFFFFFFFFFFFFFE), "rxTime": uint64(1795513441632464123), "rssi": -65.5, "snr": 27.0}}},
		Blueprint: &store.Blueprint{TypeEUI: "F200000000000001", JSON: `{"typeEui":"F200000000000001","meta":{"vendor":"Acme","name":"T"}}`},
		Decoded: &blueprint.Decoded{OK: true, Fields: []blueprint.Field{
			{Name: "Temperature", Unit: "°C", Value: json.Number("21.5")}, {Name: "_raw", Value: 1, Hidden: true}}},
	}
	b, err := UplinkPayload(ev)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	// 64 bit values exactly, above 2^53 and 2^63.
	for _, want := range []string{`"bsEui":18446744073709551614`, `"rxTime":1795513441632464123`, `"typeEui":17437937757178560513`,
		`"data":[1,255]`, `"cnt":12`, `"dlOpen":true`, `"dlAck":false`, `"meta":{"vendor":"Acme","name":"T"}`,
		`"Temperature":{"label":"","unit":"°C","value":21.5}`} {
		if !strings.Contains(s, want) {
			t.Errorf("want %s in %s", want, s)
		}
	}
	if strings.Contains(s, "_raw") {
		t.Error("hidden fields are not published")
	}
	ev.Blueprint, ev.Decoded = nil, nil
	b, _ = UplinkPayload(ev)
	if strings.Contains(string(b), "typeEui") || strings.Contains(string(b), "components") {
		t.Error(string(b))
	}
}

func TestParseRegister(t *testing.T) {
	ep, err := ParseRegister([]byte(`{"eui":144115188075855873,"shAddr":4660,"nwkKey":"000102030405060708090a0b0c0d0e0f","bidi":true,"preAttach":true,"typeEui":17437937757178560513}`))
	if err != nil {
		t.Fatal(err)
	}
	if ep.EUI != "02-00-00-00-00-00-00-01" || ep.Class != "a" || *ep.ShAddr != 0x1234 || ep.NwkKey != "000102030405060708090A0B0C0D0E0F" ||
		!ep.PreAttach || ep.Blueprint != "F200000000000001" || ep.Source != "mqtt" {
		t.Fatalf("%+v", ep)
	}
	ep, err = ParseRegister([]byte(`{"eui":"02-00-00-00-00-00-00-0a","nwkKey":"000102030405060708090A0B0C0D0E0F"}`))
	if err != nil || ep.Class != "z" || ep.EUI != "02-00-00-00-00-00-00-0A" {
		t.Fatalf("%+v %v", ep, err)
	}
	for _, bad := range []string{`{"nwkKey":"000102030405060708090A0B0C0D0E0F"}`, `{"eui":1,"nwkKey":"00"}`, `{"eui":1.5,"nwkKey":"000102030405060708090A0B0C0D0E0F"}`,
		`{"eui":1,"nwkKey":"000102030405060708090A0B0C0D0E0F","shAddr":70000}`, `{"eui":1,"nwkKey":"000102030405060708090A0B0C0D0E0F","preAttach":true}`} {
		if _, err := ParseRegister([]byte(bad)); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}

type sink struct {
	mu   sync.Mutex
	msgs []message
}

func (s *sink) publish(_ context.Context, m message) error {
	s.mu.Lock()
	s.msgs = append(s.msgs, m)
	s.mu.Unlock()
	return nil
}

func (s *sink) wait(t *testing.T, n int) []message {
	t.Helper()
	for i := 0; i < 200; i++ {
		s.mu.Lock()
		if len(s.msgs) >= n {
			out := append([]message(nil), s.msgs...)
			s.mu.Unlock()
			return out
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("want %d messages, got %d", n, len(s.msgs))
	return nil
}

func TestOutput(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	n, _ := node.New(node.Config{DataDir: dir, Store: st, Log: log})
	o, err := New(Config{TopicEUI: "00-00-00-00-00-00-00-00", AcceptRegister: true, Log: log}, n)
	if err != nil {
		t.Fatal(err)
	}
	n.AddOutput(o)
	s := &sink{}
	o.publish = s.publish
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.worker(ctx)

	o.handle("mioty/00-00-00-00-00-00-00-00/register", []byte(`{"eui":"02-00-00-00-00-00-00-0b","nwkKey":"000102030405060708090A0B0C0D0E0F","bidi":true}`))
	msgs := s.wait(t, 1)
	if msgs[0].topic != "mioty/00-00-00-00-00-00-00-00/02-00-00-00-00-00-00-0b/status" || !msgs[0].retain ||
		string(msgs[0].payload) != `{"attached":false,"registered":false}` {
		t.Fatalf("%+v %s", msgs[0], msgs[0].payload)
	}

	up := map[string]any{"epEui": uint64(0x020000000000000B), "packetCnt": uint64(1), "userData": []byte{7}, "baseStations": []any{}}
	n.Uplink("lab", up)
	n.Uplink("lab2", up)
	msgs = s.wait(t, 4)
	if string(msgs[1].payload) != `{"attached":true,"registered":false}` {
		t.Fatalf("the first uplink means attached: %s", msgs[1].payload)
	}
	if msgs[2].topic != "mioty/00-00-00-00-00-00-00-00/02-00-00-00-00-00-00-0b/uplink" || !msgs[2].retain {
		t.Fatalf("%+v", msgs[2])
	}
	if !strings.HasSuffix(msgs[3].topic, "/uplinkDuplicate") || msgs[3].retain {
		t.Fatalf("%+v", msgs[3])
	}

	o.handle("mioty/00-00-00-00-00-00-00-00/deregister", []byte(`{"eui":144115188075855883}`))
	msgs = s.wait(t, 5)
	if !strings.HasSuffix(msgs[4].topic, "/status") || msgs[4].payload != nil || !msgs[4].retain {
		t.Fatalf("removal clears the retained status: %+v", msgs[4])
	}
	if _, err := st.EndPoint("02-00-00-00-00-00-00-0B"); err == nil {
		t.Fatal("end-point still there")
	}
}

func TestParseDownlink(t *testing.T) {
	req, err := ParseDownlink([]byte(`{"data":[1,2,255],"format":4,"prio":1.5,"presched":true,"cnt":17,"queId":9}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(req.UserData) != 1 || req.UserData[0] != "0102FF" || *req.Format != 4 || *req.Prio != 1.5 || !req.Presched ||
		len(req.PacketCnt) != 1 || req.PacketCnt[0] != 17 {
		t.Fatalf("%+v", req)
	}
	if req, err := ParseDownlink([]byte(`{"data":"0aff"}`)); err != nil || req.UserData[0] != "0AFF" || req.Presched || req.PacketCnt != nil {
		t.Fatalf("hex data: %+v %v", req, err)
	}
	for _, bad := range []string{`{}`, `{"data":[256]}`, `{"data":"xyz"}`, `{"data":"01","format":300}`, `{"data":"01","cnt":-1}`, `[]`} {
		if _, err := ParseDownlink([]byte(bad)); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}
