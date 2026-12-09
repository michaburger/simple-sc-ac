package bssci

import (
	"encoding/hex"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

// dedup merges receptions of the same uplink from several base stations within a window.
// Windows are closed in the order they were opened, by one goroutine, so that uplinks are
// passed on in the order they arrived.
type dedup struct {
	window  time.Duration
	flush   func(registry.Uplink)
	mu      sync.Mutex
	open    map[string]*registry.Uplink
	order   []dedupEntry
	wake    chan struct{}
	stop    chan struct{} // closed by flushAll, ends loop
	done    chan struct{} // closed when loop has ended
	stopped sync.Once
	dropped map[string]time.Time // dropped uplinks, until the end of their window
}

type dedupEntry struct {
	key      string
	deadline time.Time
}

func newDedup(window time.Duration, flush func(registry.Uplink)) *dedup {
	d := &dedup{window: window, flush: flush, open: map[string]*registry.Uplink{}, wake: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{}), dropped: map[string]time.Time{}}
	go d.loop()
	return d
}

func (d *dedup) loop() {
	defer close(d.done)
	for {
		d.mu.Lock()
		wait := time.Hour
		if len(d.order) > 0 {
			wait = time.Until(d.order[0].deadline)
		}
		d.mu.Unlock()
		if wait > 0 {
			select {
			case <-time.After(wait):
			case <-d.wake:
				continue
			case <-d.stop:
				return
			}
		}
		d.mu.Lock()
		var due []registry.Uplink
		for len(d.order) > 0 && !time.Now().Before(d.order[0].deadline) {
			e := d.order[0]
			d.order = d.order[1:]
			if u, ok := d.open[e.key]; ok {
				due = append(due, *u)
				delete(d.open, e.key)
			}
		}
		d.mu.Unlock()
		for _, u := range due {
			d.flush(u)
		}
	}
}

// add returns false when the uplink is older than the last stored one and not part of an
// open window.
func (d *dedup) add(ep string, cnt, last int64, rec registry.Reception, data []byte, format int64, flags [3]bool) bool {
	key := ep + "/" + strconv.FormatInt(cnt, 10)
	d.mu.Lock()
	defer d.mu.Unlock()
	if u, ok := d.open[key]; ok {
		u.Receptions = append(u.Receptions, rec)
		return true
	}
	if cnt <= last {
		return false
	}
	d.open[key] = &registry.Uplink{EPEui: ep, PacketCnt: cnt, RxNs: rec.RxNs, Format: format, Payload: strings.ToUpper(hex.EncodeToString(data)), Receptions: []registry.Reception{rec},
		DlOpen: flags[0], ResponseExp: flags[1], DlAck: flags[2]}
	d.order = append(d.order, dedupEntry{key: key, deadline: time.Now().Add(d.window)})
	select {
	case d.wake <- struct{}{}:
	default:
	}
	return true
}

// dropOnce reports whether a dropped uplink is the first copy of its end-point and packet
// counter within the window, so that it is counted once.
func (d *dedup) dropOnce(ep string, cnt int64) bool {
	key := ep + "/" + strconv.FormatInt(cnt, 10)
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	for k, until := range d.dropped {
		if now.After(until) {
			delete(d.dropped, k)
		}
	}
	if _, ok := d.dropped[key]; ok {
		return false
	}
	d.dropped[key] = now.Add(d.window)
	return true
}

// flushAll stores every uplink that is still in its deduplication window, at shutdown, so
// that it is not lost when the registry closes. It waits for loop, which may be storing
// uplinks whose window just closed.
func (d *dedup) flushAll() {
	d.stopped.Do(func() { close(d.stop) })
	<-d.done
	d.mu.Lock()
	var due []registry.Uplink
	for _, e := range d.order {
		if u, ok := d.open[e.key]; ok {
			due = append(due, *u)
			delete(d.open, e.key)
		}
	}
	d.order = nil
	d.mu.Unlock()
	for _, u := range due {
		d.flush(u)
	}
}
