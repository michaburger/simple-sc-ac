package e2e

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	acapi "github.com/michaburger/simple-sc-ac/internal/ac/api"
	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/sim/load"
)

// arrivals is an AC output that notes when each uplink reaches the AC.
type arrivals struct {
	mu         sync.Mutex
	at         map[string]time.Time // "EUI/packetCnt"
	lastCnt    map[string]uint64    // by EUI
	dups       int
	outOfOrder int // packet counter not above the one before of the same end-point
	first      time.Time
	last       time.Time
}

func newArrivals() *arrivals {
	return &arrivals{at: map[string]time.Time{}, lastCnt: map[string]uint64{}}
}

func (a *arrivals) Uplink(ev node.UplinkEvent) {
	now := time.Now()
	cnt, _ := schema.AsUint64(ev.Msg["packetCnt"])
	k := ev.EndPoint.EUI + "/" + strconv.FormatUint(cnt, 10)
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.at[k]; ok || ev.Duplicate {
		a.dups++
		return
	}
	a.at[k] = now
	if prev, ok := a.lastCnt[ev.EndPoint.EUI]; ok && cnt <= prev {
		a.outOfOrder++
	}
	a.lastCnt[ev.EndPoint.EUI] = cnt
	if a.first.IsZero() {
		a.first = now
	}
	a.last = now
}

func (a *arrivals) EndPointChanged(string) {}

func (a *arrivals) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.at)
}

// dbSize is the size of a SQLite database after its write-ahead log is written back
// into the file, through a second connection.
func dbSize(t *testing.T, file string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", file+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil && v > 0 {
		return v
	}
	return def
}

// TestLoad measures the capacity of SC and AC in one process: SSCAC_LOAD_ENDPOINTS
// pre-attached class z end-points (default 1000) send SSCAC_LOAD_RATE uplinks per second
// (default 50) for SSCAC_LOAD_SECONDS (default 30) through one simulated base station.
// It runs only with SSCAC_LOAD=1:
//
//	SSCAC_LOAD=1 go test ./internal/e2e -run TestLoad -v
//
// No uplink may be lost on the way to the AC.
func TestLoad(t *testing.T) {
	if os.Getenv("SSCAC_LOAD") != "1" {
		t.Skip("load test, set SSCAC_LOAD=1 to run it")
	}
	n := envInt("SSCAC_LOAD_ENDPOINTS", 1000)
	rate := envInt("SSCAC_LOAD_RATE", 50)
	dur := time.Duration(envInt("SSCAC_LOAD_SECONDS", 30)) * time.Second
	ver := os.Getenv("SSCAC_LOAD_BSSCI")
	if ver == "" {
		ver = "1.1.0"
	}

	s := startSCWith(t, &sc{eui: scEUI, bufferMax: 10000}) // the default buffer of simple-sc
	acEUI := idt.EUI64(0x02000000000000A1)
	arr := newArrivals()
	a := startACWith(t, s, enrollAC(t, s, acEUI, "lab"), acEUI, node.Config{DedupWindow: 500 * time.Millisecond}, arr)
	waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })
	srv := httptest.NewServer((&acapi.API{Node: a.node, Store: a.store, ACEui: acEUI}).Handler())
	t.Cleanup(srv.Close)

	ctx := context.Background()
	devs, err := load.Generate(n, 0x0200000000200000)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if err := load.Register(ctx, http.DefaultClient, srv.URL, devs, 8); err != nil {
		t.Fatal(err)
	}
	regTime := time.Since(t0)
	if eps, _ := s.reg.EndPoints(false); len(eps) != n {
		t.Fatalf("%d end-points at the SC, want %d", len(eps), n)
	}
	b := dialBSWith(t, s, 0x02000000000000B1, ver, 0)
	deadline := time.Now().Add(time.Minute)
	for _, d := range devs {
		for _, ok := b.Known(d.EP.EUI.String()); !ok; _, ok = b.Known(d.EP.EUI.String()) {
			if time.Now().After(deadline) {
				t.Fatal("end-points not propagated to the base station")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	scFile, acFile := filepath.Join(s.dir, "sc.sqlite"), filepath.Join(a.dir, "ac.sqlite")
	scBefore, acBefore := dbSize(t, scFile), dbSize(t, acFile)

	var sentMu sync.Mutex
	sent := map[string]time.Time{}
	runStart := time.Now()
	res, err := load.Run(ctx, b, devs, load.Config{Rate: float64(rate), Duration: dur, OnSent: func(d *load.Device, cnt uint32, at time.Time) {
		sentMu.Lock()
		sent[d.EP.EUI.String()+"/"+strconv.FormatUint(uint64(cnt), 10)] = at
		sentMu.Unlock()
	}})
	if err != nil {
		t.Fatal(err)
	}
	drain := time.Now().Add(30 * time.Second)
	for arr.count() < res.Accepted && time.Now().Before(drain) {
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(time.Second) // late duplicates
	scAfter, acAfter := dbSize(t, scFile), dbSize(t, acFile)

	arr.mu.Lock()
	var e2e []time.Duration
	lost := 0
	for k, at := range sent {
		if got, ok := arr.at[k]; ok {
			e2e = append(e2e, got.Sub(at))
		} else {
			lost++
		}
	}
	acRate := 0.0
	if span := arr.last.Sub(runStart); span > 0 {
		acRate = float64(len(arr.at)) / span.Seconds()
	}
	received, dups, outOfOrder := len(arr.at), arr.dups, arr.outOfOrder
	arr.mu.Unlock()
	sort.Slice(e2e, func(i, j int) bool { return e2e[i] < e2e[j] })

	per := func(before, after int64) string {
		g := after - before
		if received == 0 {
			return fmt.Sprintf("%+d bytes", g)
		}
		return fmt.Sprintf("%d to %d bytes (%+.1f KiB, %.0f bytes per uplink)", before, after, float64(g)/1024, float64(g)/float64(received))
	}
	t.Logf("machine: %s/%s, %d CPUs, BSSCI %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), ver)
	t.Logf("registration: %d end-points over the AC REST interface in %s (%.0f per second)", n, regTime.Round(time.Millisecond), float64(n)/regTime.Seconds())
	t.Logf("base station: %s", res)
	t.Logf("AC: %d uplinks received, %.1f uplinks/s from the first uplink sent to the last received, %d lost, %d duplicates, %d out of order", received, acRate, lost, dups, outOfOrder)
	t.Logf("base station to AC: p50 %s, p95 %s, p99 %s, max %s (includes the SC dedup window of 200ms)",
		load.Percentile(e2e, 50).Round(time.Millisecond), load.Percentile(e2e, 95).Round(time.Millisecond),
		load.Percentile(e2e, 99).Round(time.Millisecond), load.Percentile(e2e, 100).Round(time.Millisecond))
	t.Logf("SC database: %s", per(scBefore, scAfter))
	t.Logf("AC database: %s", per(acBefore, acAfter))
	if res.Errors != 0 || lost != 0 || res.Accepted != res.Sent || dups != 0 || outOfOrder != 0 {
		t.Fatalf("%d errors, %d of %d uplinks lost, %d duplicates, %d out of order", res.Errors, lost, res.Sent, dups, outOfOrder)
	}
}
