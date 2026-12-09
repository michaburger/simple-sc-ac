// Package load sends uplinks of many simulated end-points through one simulated base
// station at a fixed rate and measures how the Service Center answers. It is the load
// mode of sim-bs and of the load test.
//
// The end-points are class z and pre-attached: they are registered at simple-ac with a
// short address and preAttach, so the Service Center takes their uplinks without an
// attach. Their keys are generated for each run.
package load

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
)

// MaxEndPoints is the largest number of end-points, one short address each.
const MaxEndPoints = 0x10000

// Device is one simulated end-point.
type Device struct {
	EP     *bs.EndPoint
	ShAddr uint16
	mu     sync.Mutex // one uplink of a device at a time
}

// Generate makes n end-points with EUIs counting up from first and fresh random keys.
func Generate(n int, first idt.EUI64) ([]*Device, error) {
	if n <= 0 || n > MaxEndPoints {
		return nil, fmt.Errorf("load: %d end-points, want 1 to %d", n, MaxEndPoints)
	}
	out := make([]*Device, n)
	for i := range out {
		key := make([]byte, 16)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		out[i] = &Device{EP: &bs.EndPoint{EUI: first + idt.EUI64(i), NwkKey: key}, ShAddr: uint16(i)}
	}
	return out, nil
}

// Key returns the network key as 32 hex digits.
func (d *Device) Key() string { return strings.ToUpper(hex.EncodeToString(d.EP.NwkKey)) }

// Register adds the end-points at simple-ac over its REST interface (base is e.g.
// http://localhost:8108), as class z, pre-attached, which registers them at its Service
// Centers. workers requests run in parallel.
func Register(ctx context.Context, c *http.Client, base string, devs []*Device, workers int) error {
	return each(ctx, devs, workers, func(d *Device) error {
		body, _ := json.Marshal(map[string]any{"epEui": d.EP.EUI.String(), "nwkKey": d.Key(), "class": "z",
			"shAddr": fmt.Sprintf("%04X", d.ShAddr), "preAttach": true, "name": "load"})
		return request(ctx, c, "POST", strings.TrimSuffix(base, "/")+"/api/endpoints", body, http.StatusCreated)
	})
}

// Remove deletes the end-points at simple-ac, which deregisters them.
func Remove(ctx context.Context, c *http.Client, base string, devs []*Device, workers int) error {
	return each(ctx, devs, workers, func(d *Device) error {
		return request(ctx, c, "DELETE", strings.TrimSuffix(base, "/")+"/api/endpoints/"+d.EP.EUI.String(), nil, http.StatusNoContent)
	})
}

func request(ctx context.Context, c *http.Client, method, url string, body []byte, want int) error {
	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
	if res.StatusCode != want {
		return fmt.Errorf("%s %s: %s %s", method, url, res.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}

// each runs fn for every device, workers at a time, and returns the first error.
func each(ctx context.Context, devs []*Device, workers int, fn func(*Device) error) error {
	if workers < 1 {
		workers = 1
	}
	ch := make(chan *Device)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var first error
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range ch {
				if err := fn(d); err != nil {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
				}
			}
		}()
	}
	for _, d := range devs {
		mu.Lock()
		stop := first != nil
		mu.Unlock()
		if stop || ctx.Err() != nil {
			break
		}
		ch <- d
	}
	close(ch)
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return first
}

// Config of a load run.
type Config struct {
	Rate     float64       // uplinks per second over all end-points
	Duration time.Duration // how long uplinks are started
	// InFlight is the largest number of uplinks waiting for the answer of the Service
	// Center, default 64. When it is reached, the run falls behind the rate.
	InFlight int
	// OnSent, if set, is called just before an uplink is sent.
	OnSent func(d *Device, packetCnt uint32, at time.Time)
}

// Result of a load run.
type Result struct {
	Sent     int // uplinks sent
	Accepted int // answered by the Service Center without error
	Errors   int
	FirstErr string
	Elapsed  time.Duration // from the first uplink to the last answer
	// Latencies are the times from sending ulData to the answer of the Service Center,
	// of the accepted uplinks, sorted.
	Latencies []time.Duration
}

// Rate is the achieved rate of accepted uplinks per second.
func (r Result) Rate() float64 {
	if r.Elapsed <= 0 {
		return 0
	}
	return float64(r.Accepted) / r.Elapsed.Seconds()
}

// Percentile returns the latency below which p (0 to 100) percent of the answers came.
func (r Result) Percentile(p float64) time.Duration {
	return Percentile(r.Latencies, p)
}

// Percentile of sorted durations, nearest rank.
func Percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	i := int(p/100*float64(len(sorted))+0.5) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(sorted) {
		i = len(sorted) - 1
	}
	return sorted[i]
}

// String is the summary sim-bs prints.
func (r Result) String() string {
	s := fmt.Sprintf("sent %d, accepted %d, errors %d, %.1f uplinks/s over %s, Service Center answer p50 %s p95 %s p99 %s max %s",
		r.Sent, r.Accepted, r.Errors, r.Rate(), r.Elapsed.Round(time.Millisecond),
		r.Percentile(50).Round(10*time.Microsecond), r.Percentile(95).Round(10*time.Microsecond),
		r.Percentile(99).Round(10*time.Microsecond), r.Percentile(100).Round(10*time.Microsecond))
	if r.FirstErr != "" {
		s += ", first error: " + r.FirstErr
	}
	return s
}

// Run sends uplinks of the devices in turn at cfg.Rate for cfg.Duration and waits for
// the last answer. Each uplink carries a 4 byte sequence number over the whole run.
func Run(ctx context.Context, b *bs.BS, devs []*Device, cfg Config) (Result, error) {
	if len(devs) == 0 {
		return Result{}, errors.New("load: no end-points")
	}
	if cfg.Rate <= 0 || cfg.Duration <= 0 {
		return Result{}, errors.New("load: rate and duration have to be more than 0")
	}
	if cfg.InFlight <= 0 {
		cfg.InFlight = 64
	}
	var (
		mu  sync.Mutex
		res Result
		wg  sync.WaitGroup
	)
	slots := make(chan struct{}, cfg.InFlight)
	interval := time.Duration(float64(time.Second) / cfg.Rate)
	start := time.Now()
	end := start.Add(cfg.Duration)
	var lastAnswer time.Time
	for i := 0; ; i++ {
		next := start.Add(time.Duration(i) * interval)
		if !next.Before(end) {
			break
		}
		if d := time.Until(next); d > 0 {
			select {
			case <-time.After(d):
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			break
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
		d := devs[i%len(devs)]
		seq := uint32(i)
		res.Sent++
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			d.mu.Lock()
			d.EP.PacketCnt++
			cnt := d.EP.PacketCnt
			data := binary.BigEndian.AppendUint32(nil, seq)
			t0 := time.Now()
			if cfg.OnSent != nil {
				cfg.OnSent(d, cnt, t0)
			}
			err := b.Uplink(ctx, d.EP, cnt, data, 12, -75)
			t1 := time.Now()
			d.mu.Unlock()
			mu.Lock()
			defer mu.Unlock()
			if t1.After(lastAnswer) {
				lastAnswer = t1
			}
			if err != nil {
				res.Errors++
				if res.FirstErr == "" {
					res.FirstErr = err.Error()
				}
				return
			}
			res.Accepted++
			res.Latencies = append(res.Latencies, t1.Sub(t0))
		}()
	}
	wg.Wait()
	res.Elapsed = lastAnswer.Sub(start)
	sort.Slice(res.Latencies, func(i, j int) bool { return res.Latencies[i] < res.Latencies[j] })
	return res, ctx.Err()
}
