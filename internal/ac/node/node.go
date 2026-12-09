// Package node is the core of simple-ac: its end-points, the connections to the Service
// Centers from the enrollment bundles in <data>/sc, and what arrives from them.
package node

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/scclient"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/onboard"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
)

// Files of one Service Center below <data>/sc/<name>/.
const (
	BundleFile = "bundle.json"
	KeyFile    = "client.key"
)

// Config of the node.
type Config struct {
	DataDir         string
	ACEui           idt.EUI64
	Schemas         *schema.Set
	Store           *store.Store
	Log             *slog.Logger
	Trace           trace.Sink
	ResponseTimeout time.Duration
	IdlePing        time.Duration
	SwVersion       string
	// Passports reads passport files, nil: no passport import.
	Passports *passport.Reader
	// AllowPlaintextKeys and AllowUnsigned relax the passport checks, see config.Passport.
	AllowPlaintextKeys bool
	AllowUnsigned      bool
	// Blueprints decodes payloads, nil: no decoding.
	Blueprints *blueprint.Engine
	// DedupWindow is how long an uplink of an end-point registered at several Service
	// Centers waits for the same uplink from the others. 0: no waiting.
	DedupWindow time.Duration
	// DLMaxBytes is the largest downlink user data taken, 0: DefaultDLMaxBytes.
	DLMaxBytes int
}

// DefaultDLMaxBytes is the downlink size limit of common base stations.
const DefaultDLMaxBytes = 200

// Node is a running Application Center.
type Node struct {
	cfg     Config
	mu      sync.Mutex
	clients map[string]*scclient.Client
	stops   map[string]context.CancelFunc // ends the connection loop of a client
	runCtx  context.Context               // set by Run, used to start Service Centers added later
	// importMu makes passport imports one after the other, for the iat rule.
	importMu sync.Mutex
	outputs  []Output
	dedupMu  sync.Mutex
	pending  map[string]*pendingUplink
}

// New loads the Service Centers from <data>/sc. A broken bundle is logged and skipped.
func New(cfg Config) (*Node, error) {
	if cfg.DLMaxBytes <= 0 {
		cfg.DLMaxBytes = DefaultDLMaxBytes
	}
	n := &Node{cfg: cfg, clients: map[string]*scclient.Client{}, stops: map[string]context.CancelFunc{}, pending: map[string]*pendingUplink{}}
	dirs, _ := filepath.Glob(filepath.Join(cfg.DataDir, "sc", "*", BundleFile))
	for _, f := range dirs {
		if err := n.load(filepath.Dir(f)); err != nil {
			cfg.Log.Error("Service Center not loaded", "dir", filepath.Dir(f), "err", err)
		}
	}
	return n, nil
}

func (n *Node) load(dir string) error {
	b, err := onboard.Read(filepath.Join(dir, BundleFile))
	if err != nil {
		return err
	}
	key, err := os.ReadFile(filepath.Join(dir, KeyFile))
	if err != nil {
		return fmt.Errorf("client key: %w", err)
	}
	c, err := scclient.New(scclient.Config{Bundle: b, KeyPEM: key, ACEui: n.cfg.ACEui, Schemas: n.cfg.Schemas, Handler: n,
		Log: n.cfg.Log, Trace: n.cfg.Trace, ResponseTimeout: n.cfg.ResponseTimeout, IdlePing: n.cfg.IdlePing,
		Name: "simple-ac", SwVersion: n.cfg.SwVersion})
	if err != nil {
		return err
	}
	n.mu.Lock()
	n.clients[b.Name] = c
	n.mu.Unlock()
	return nil
}

// Run connects to all Service Centers until ctx ends.
func (n *Node) Run(ctx context.Context) {
	n.mu.Lock()
	n.runCtx = ctx
	n.mu.Unlock()
	for _, c := range n.Clients() {
		n.start(ctx, c)
	}
	if len(n.Clients()) == 0 {
		n.cfg.Log.Warn("no Service Center configured, add one with: simple-ac sc add <bundle.json>")
	}
	<-ctx.Done()
}

// start runs the connection loop of a client until ctx ends or the client is removed.
func (n *Node) start(ctx context.Context, c *scclient.Client) {
	cctx, cancel := context.WithCancel(ctx)
	n.mu.Lock()
	if old := n.stops[c.Name()]; old != nil {
		old()
	}
	n.stops[c.Name()] = cancel
	n.mu.Unlock()
	go c.Run(cctx)
}

// RemoveServiceCenter disconnects from a Service Center and moves its folder, with the
// key, to <data>/sc-removed. The end-points stay registered there until the Service
// Center removes them.
func (n *Node) RemoveServiceCenter(name string) error {
	n.mu.Lock()
	c, ok := n.clients[name]
	stop := n.stops[name]
	delete(n.clients, name)
	delete(n.stops, name)
	n.mu.Unlock()
	if !ok {
		return store.ErrNotFound
	}
	if stop != nil {
		stop()
	}
	c.Disconnect(context.Background())
	if err := RemoveFolder(n.cfg.DataDir, name); err != nil {
		return err
	}
	_ = n.cfg.Store.DeleteRegistrations(name)
	n.cfg.Log.Info("Service Center removed", "sc", name)
	return nil
}

// RemoveFolder moves the folder of a Service Center to <data>/sc-removed/<name>-<time>.
func RemoveFolder(dataDir, name string) error {
	src := filepath.Join(dataDir, "sc", name)
	if _, err := os.Stat(filepath.Join(src, BundleFile)); err != nil {
		return fmt.Errorf("Service Center %q: %w", name, err)
	}
	dst := filepath.Join(dataDir, "sc-removed")
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return err
	}
	return os.Rename(src, filepath.Join(dst, fmt.Sprintf("%s-%d", name, time.Now().Unix())))
}

// AddServiceCenter imports a bundle (JSON) and connects to the Service Center at once.
func (n *Node) AddServiceCenter(bundleJSON []byte) (onboard.Bundle, error) {
	tmp, err := os.CreateTemp("", "bundle-*.json")
	if err != nil {
		return onboard.Bundle{}, err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bundleJSON); err != nil {
		tmp.Close()
		return onboard.Bundle{}, err
	}
	tmp.Close()
	b, err := Import(n.cfg.DataDir, tmp.Name(), n.cfg.ACEui)
	if err != nil {
		return b, err
	}
	n.mu.Lock()
	old := n.clients[b.Name]
	ctx := n.runCtx
	n.mu.Unlock()
	if old != nil {
		n.mu.Lock()
		if stop := n.stops[b.Name]; stop != nil {
			stop()
		}
		n.mu.Unlock()
		old.Disconnect(context.Background())
	}
	if err := n.load(filepath.Join(n.cfg.DataDir, "sc", b.Name)); err != nil {
		return b, err
	}
	if c, ok := n.Client(b.Name); ok && ctx != nil {
		n.start(ctx, c)
	}
	return b, nil
}

// RequestFor creates key and certificate request for a Service Center and returns the
// request.
func (n *Node) RequestFor(name string) ([]byte, error) {
	file, err := Request(n.cfg.DataDir, name, n.cfg.ACEui)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

// Blueprints returns the blueprint engine, nil if none is configured.
func (n *Node) Blueprints() *blueprint.Engine { return n.cfg.Blueprints }

// Clients returns the Service Center connections, sorted by name.
func (n *Node) Clients() []*scclient.Client {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]*scclient.Client, 0, len(n.clients))
	for _, c := range n.clients {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Client returns one connection.
func (n *Node) Client(name string) (*scclient.Client, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	c, ok := n.clients[name]
	return c, ok
}

// ErrOneSC refuses a second Service Center for a class b or c end-point.
var ErrOneSC = errors.New("class b and c end-points are registered at one Service Center only")

func (n *Node) register(ctx context.Context, c *scclient.Client, ep store.EndPoint) error {
	if ep.Class == "b" || ep.Class == "c" {
		regs, _ := n.cfg.Store.Registrations(ep.EUI)
		for _, r := range regs {
			if r.SC != c.Name() && r.State == "registered" {
				_ = n.cfg.Store.SetRegistration(ep.EUI, c.Name(), "failed", ErrOneSC.Error()+", it is at "+r.SC)
				return ErrOneSC
			}
		}
	}
	err := c.Register(ctx, ep)
	state, text := "registered", ""
	if err != nil {
		state, text = "failed", err.Error()
		if errors.Is(err, scclient.ErrNotConnected) {
			state, text = "pending", ""
		}
	}
	_ = n.cfg.Store.SetRegistration(ep.EUI, c.Name(), state, text)
	return err
}

// Connected registers every end-point at a Service Center that just connected.
func (n *Node) Connected(c *scclient.Client) {
	eps, err := n.cfg.Store.EndPoints()
	if err != nil {
		n.cfg.Log.Error("end-points", "err", err)
		return
	}
	ok := 0
	for _, ep := range eps {
		if err := n.register(context.Background(), c, ep); err != nil {
			n.cfg.Log.Warn("registration failed", "sc", c.Name(), "epEui", ep.EUI, "err", err)
		} else {
			ok++
		}
	}
	n.cfg.Log.Info("end-points registered", "sc", c.Name(), "registered", ok, "total", len(eps))
	for _, ep := range eps {
		n.emitChanged(ep.EUI)
	}
}

// AddEndPoint stores an end-point and registers it at every connected Service Center.
func (n *Node) AddEndPoint(ctx context.Context, ep store.EndPoint) ([]store.Registration, error) {
	if err := n.cfg.Store.PutEndPoint(ep); err != nil {
		return nil, err
	}
	for _, c := range n.Clients() {
		if err := n.register(ctx, c, ep); err != nil && !errors.Is(err, scclient.ErrNotConnected) {
			n.cfg.Log.Warn("registration failed", "sc", c.Name(), "epEui", ep.EUI, "err", err)
		}
	}
	n.emitChanged(ep.EUI)
	return n.cfg.Store.Registrations(ep.EUI)
}

// RemoveEndPoint deregisters an end-point everywhere and deletes it.
func (n *Node) RemoveEndPoint(ctx context.Context, eui string) error {
	if _, err := n.cfg.Store.EndPoint(eui); err != nil {
		return err
	}
	for _, c := range n.Clients() {
		if err := c.Deregister(ctx, eui); err != nil && !errors.Is(err, scclient.ErrNotConnected) {
			n.cfg.Log.Warn("deregistration failed", "sc", c.Name(), "epEui", eui, "err", err)
		}
	}
	err := n.cfg.Store.DeleteEndPoint(eui)
	n.emitChanged(eui)
	return err
}

func euiText(v any) string {
	u, _ := schema.AsUint64(v)
	return idt.EUI64(u).String()
}

// receptions turns the baseStations array into JSON-friendly maps with EUIs as text.
func receptions(v any) []map[string]any {
	arr, _ := v.([]any)
	out := make([]map[string]any, 0, len(arr))
	for _, e := range arr {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		r := make(map[string]any, len(m))
		for k, val := range m {
			if k == "bsEui" {
				r[k] = euiText(val)
			} else {
				r[k] = val
			}
		}
		out = append(out, r)
	}
	return out
}

// Uplink handles an uplink from a Service Center.
func (n *Node) Uplink(sc string, msg map[string]any) {
	if n.cfg.DedupWindow > 0 && n.multiSC(euiText(msg["epEui"])) {
		n.collect(sc, msg)
		return
	}
	n.accept(sc, msg)
}

// flag returns a bool field of a message, nil if it is not there.
func flag(msg map[string]any, name string) *bool {
	b, ok := msg[name].(bool)
	if !ok {
		return nil
	}
	return &b
}

// accept stores an uplink, decodes it and passes it to the outputs. The same uplink
// arriving again adds its receptions to the stored one and goes to the outputs as a
// duplicate. An empty payload is stored with a note and not decoded. The dlAck flag
// sets the state of the class A downlink sent in the window before.
func (n *Node) accept(sc string, msg map[string]any) {
	arrived := time.Now().UnixNano() // a downlink held after this waits for the next window
	ep := euiText(msg["epEui"])
	cnt, _ := schema.AsInt64(msg["packetCnt"])
	format, _ := schema.AsInt64(msg["format"])
	data, _ := schema.AsBytes(msg["userData"])
	recs := receptions(msg["baseStations"])
	var rx int64
	if len(recs) > 0 {
		rx, _ = schema.AsInt64(recs[0]["rxTime"])
	}
	known, err := n.cfg.Store.EndPoint(ep)
	if err != nil {
		n.cfg.Log.Warn("uplink of an end-point this AC does not know", "sc", sc, "epEui", ep)
		return
	}
	before, _ := n.cfg.Store.StateOf(ep)
	note := ""
	if len(data) == 0 {
		note = store.NoteEmpty
		if before.Status == "detached" && before.DetachPacketCnt == cnt {
			note = store.NoteDetach
		}
	}
	ack := flag(msg, "dlAck")
	id, fresh, err := n.cfg.Store.AddUplinkID(store.Uplink{SC: sc, EPEui: ep, PacketCnt: cnt, RxNs: rx, Format: format,
		Payload: strings.ToUpper(hex.EncodeToString(data)), Receptions: recs, DlOpen: flag(msg, "dlOpen"),
		ResponseExp: flag(msg, "responseExp"), DlAck: ack, Duplicate: flag(msg, "duplicate"), Note: note})
	if err != nil {
		n.cfg.Log.Error("uplink not stored", "epEui", ep, "err", err)
		return
	}
	if !fresh {
		n.cfg.Log.Info("uplink already received", "sc", sc, "epEui", ep, "packetCnt", cnt)
		if err := n.cfg.Store.AddReceptions(ep, cnt, recs); err != nil {
			n.cfg.Log.Warn("receptions not added", "epEui", ep, "err", err)
		}
		n.emitUplink(UplinkEvent{SC: sc, EndPoint: known, Msg: msg, Duplicate: true})
		return
	}
	n.cfg.Log.Info("uplink", "sc", sc, "epEui", ep, "packetCnt", cnt, "bytes", len(data), "baseStations", len(recs))
	if before.Status != "attached" {
		n.emitChanged(ep) // an uplink means attached
	}
	if ack != nil {
		n.acknowledge(ep, cnt-1, *ack, "dlAck", cnt)
	}
	if open, _ := msg["dlOpen"].(bool); open {
		go n.release(sc, ep, arrived) // not on the connection goroutine, which reads the answer
	}
	bp, d, _ := n.decode(id, known, format, data)
	n.emitUplink(UplinkEvent{SC: sc, EndPoint: known, Msg: msg, Blueprint: bp, Decoded: d})
}

// EndPointStatus handles an end-point status from a Service Center. An over-the-air
// attach (with attachCnt) starts a new session: the packet counter starts again and
// downlinks of the old session are no longer acknowledged. An over-the-air detach keeps
// its packet counter, to mark the empty detach uplink.
func (n *Node) EndPointStatus(sc string, msg map[string]any) {
	ep := euiText(msg["epEui"])
	status, _ := msg["epStatus"].(string)
	bs := ""
	if recs := receptions(msg["baseStations"]); len(recs) > 0 {
		bs, _ = recs[0]["bsEui"].(string)
	}
	_ = n.cfg.Store.SetStatus(ep, status, sc, bs)
	attach, hasAttach := schema.AsInt64(msg["attachCnt"])
	switch status {
	case "attached":
		if hasAttach {
			if err := n.cfg.Store.Attached(ep, attach); err != nil {
				n.cfg.Log.Warn("attach not stored", "epEui", ep, "err", err)
			}
		}
	case "detached":
		if cnt, ok := schema.AsInt64(msg["packetCnt"]); ok {
			var a *int64
			if hasAttach {
				a = &attach
			}
			if err := n.cfg.Store.Detached(ep, a, cnt); err != nil {
				n.cfg.Log.Warn("detach not stored", "epEui", ep, "err", err)
			}
		}
	}
	n.cfg.Log.Info("end-point status", "sc", sc, "epEui", ep, "status", status)
	n.emitChanged(ep)
}
