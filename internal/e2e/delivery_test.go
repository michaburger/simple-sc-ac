package e2e

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	acstore "github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sim/load"
)

// countHandler counts the log records whose message contains a text.
type countHandler struct {
	slog.Handler
	text string
	n    *atomic.Int64
}

func (h countHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h countHandler) Handle(ctx context.Context, r slog.Record) error {
	if strings.Contains(r.Message, h.text) {
		h.n.Add(1)
	}
	return nil
}

func (h countHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h countHandler) WithGroup(string) slog.Handler      { return h }

// When the delivery queue to a connected AC is full, the uplinks wait in the buffer of
// the SC and follow once the queue is empty: every uplink reaches the AC, once, and in
// packet order per end-point. The full queue is logged once per burst, not per uplink.
func TestDeliveryQueueOverflow(t *testing.T) {
	full := &atomic.Int64{}
	s := startSCWith(t, &sc{eui: scEUI, deliveryQueue: 4, bufferMax: 10000,
		log: slog.New(countHandler{text: "delivery queue full", n: full})})
	acEUI := idt.EUI64(0x02000000000000A2)
	arr := newArrivals()
	a := startACWith(t, s, enrollAC(t, s, acEUI, "lab"), acEUI, node.Config{}, arr)
	waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })

	ctx := context.Background()
	devs, err := load.Generate(10, 0x0200000000300000)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devs {
		sh := idt.ShortAddr(d.ShAddr)
		if _, err := a.node.AddEndPoint(ctx, acstore.EndPoint{EUI: d.EP.EUI.String(), NwkKey: d.Key(), Class: "z", PreAttach: true, ShAddr: &sh}); err != nil {
			t.Fatal(err)
		}
	}
	b := dialBS(t, s, 0x02000000000000B1)
	// Far more than the SC can pass on through a queue of 4.
	const total = 300
	res, err := load.Run(ctx, b, devs, load.Config{Rate: 1000, Duration: total * time.Millisecond, InFlight: 32})
	if err != nil || res.Accepted != total {
		t.Fatalf("%v: %s", err, res)
	}
	deadline := time.Now().Add(20 * time.Second)
	for arr.count() < total && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond) // late duplicates
	arr.mu.Lock()
	got, dups, ooo := len(arr.at), arr.dups, arr.outOfOrder
	arr.mu.Unlock()
	if got != total || dups != 0 || ooo != 0 {
		t.Fatalf("at the AC: %d of %d uplinks, %d duplicates, %d out of order", got, total, dups, ooo)
	}
	if full.Load() == 0 {
		t.Fatal("the queue was never full, the test does not test the overflow")
	}
	if n := full.Load(); n > total/10 {
		t.Fatalf("queue full logged %d times for %d uplinks", n, total)
	}
	usage, _ := s.reg.UsageOf(acEUI.String(), 1)
	if len(usage) != 1 || usage[0].Counters["uplinks_delivered"] != total || usage[0].Counters["uplinks_dropped"] != 0 {
		t.Fatalf("usage %+v", usage)
	}
	t.Logf("%s; queue full logged %d times", res, full.Load())
}
