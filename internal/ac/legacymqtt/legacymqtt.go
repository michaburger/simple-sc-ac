// Package legacymqtt is the optional MQTT output of simple-ac in the form of the earlier
// Fraunhofer Application Center, so that existing integrations work unchanged:
//
//	mioty/<ac>/<ep>/uplink           uplinks, retained
//	mioty/<ac>/<ep>/uplinkDuplicate  uplinks received again, e.g. through a second SC
//	mioty/<ac>/<ep>/status           {"attached": ..., "registered": ...}, retained
//	mioty/<ac>/register              add an end-point
//	mioty/<ac>/deregister            remove an end-point
//	mioty/<ac>/<ep>/downlink         queue a downlink
//
// EUIs in topics are lower case with dashes. In payloads EUIs and times are JSON
// integers, written exactly as unsigned 64 bit numbers.
package legacymqtt

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/eclipse/paho.golang/autopaho"
	"github.com/eclipse/paho.golang/paho"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
)

// Config of the output.
type Config struct {
	Broker   string // e.g. mqtt://localhost:1883 or tls://broker:8883
	Username string
	Password string
	ClientID string
	// TopicEUI is the AC EUI in the topics. The earlier Application Center used
	// 00-00-00-00-00-00-00-00, which existing flows subscribe to.
	TopicEUI string
	// AcceptRegister lets clients add and remove end-points over register and deregister.
	AcceptRegister bool
	// AcceptDownlink lets clients queue downlinks over mioty/<ac>/<ep>/downlink.
	AcceptDownlink bool
	Log            *slog.Logger
}

// message is one publish.
type message struct {
	topic   string
	payload []byte
	retain  bool
}

// Output publishes to the broker. Publishing is done by one worker, so that the calls
// from the node never wait for the broker.
type Output struct {
	cfg   Config
	node  *node.Node
	root  string
	queue chan message
	// publish sends one message, replaced in tests.
	publish func(ctx context.Context, m message) error
}

// New checks the configuration.
func New(cfg Config, n *node.Node) (*Output, error) {
	eui, err := idt.ParseEUI64(strings.ToUpper(cfg.TopicEUI))
	if err != nil {
		return nil, fmt.Errorf("legacy MQTT topic EUI: %w", err)
	}
	return &Output{cfg: cfg, node: n, root: "mioty/" + strings.ToLower(eui.String()), queue: make(chan message, 1000)}, nil
}

// topic returns the topic of an end-point.
func (o *Output) topic(eui, leaf string) string {
	return o.root + "/" + strings.ToLower(eui) + "/" + leaf
}

func (o *Output) enqueue(m message) {
	select {
	case o.queue <- m:
	default:
		o.cfg.Log.Warn("legacy MQTT queue full, message dropped", "topic", m.topic)
	}
}

// Uplink publishes an uplink.
func (o *Output) Uplink(ev node.UplinkEvent) {
	payload, err := UplinkPayload(ev)
	if err != nil {
		o.cfg.Log.Error("legacy MQTT uplink", "err", err)
		return
	}
	if ev.Duplicate {
		o.enqueue(message{topic: o.topic(ev.EndPoint.EUI, "uplinkDuplicate"), payload: payload})
		return
	}
	o.enqueue(message{topic: o.topic(ev.EndPoint.EUI, "uplink"), payload: payload, retain: true})
}

// EndPointChanged publishes the status of an end-point, or clears it when the end-point
// was removed.
func (o *Output) EndPointChanged(eui string) {
	payload, ok := o.statusPayload(eui)
	if !ok {
		// An empty retained message removes the retained status.
		o.enqueue(message{topic: o.topic(eui, "status"), payload: nil, retain: true})
		return
	}
	o.enqueue(message{topic: o.topic(eui, "status"), payload: payload, retain: true})
}

// statusPayload returns {"attached": ..., "registered": ...}: attached after an uplink or
// an attach, or when pre-attached; registered when at least one Service Center has it.
func (o *Output) statusPayload(eui string) ([]byte, bool) {
	st := o.node.Store()
	ep, err := st.EndPoint(eui)
	if err != nil {
		return nil, false
	}
	attached := ep.PreAttach
	if s, err := st.StateOf(eui); err == nil {
		attached = s.Status == "attached" || (s.Status == "" && ep.PreAttach)
	}
	registered := false
	regs, _ := st.Registrations(eui)
	for _, r := range regs {
		if r.State == "registered" {
			registered = true
		}
	}
	b, _ := json.Marshal(map[string]bool{"attached": attached, "registered": registered})
	return b, true
}

// publishAll publishes the status of every end-point, after each connect to the broker.
func (o *Output) publishAll() {
	eps, err := o.node.Store().EndPoints()
	if err != nil {
		o.cfg.Log.Error("legacy MQTT status", "err", err)
		return
	}
	for _, ep := range eps {
		o.EndPointChanged(ep.EUI)
	}
}

// UplinkPayload returns the JSON of an uplink. typeEui and meta only with a blueprint,
// components only for a decoded uplink.
func UplinkPayload(ev node.UplinkEvent) ([]byte, error) {
	m := ev.Msg
	cnt, _ := schema.AsUint64(m["packetCnt"])
	format, _ := schema.AsUint64(m["format"])
	data, _ := schema.AsBytes(m["userData"])
	ints := make([]int, len(data))
	for i, b := range data {
		ints[i] = int(b)
	}
	bs, _ := m["baseStations"].([]any)
	if bs == nil {
		bs = []any{}
	}
	out := map[string]any{
		"baseStations": bs, "cnt": cnt, "data": ints, "format": format,
		"dlOpen": boolOf(m["dlOpen"]), "responseExp": boolOf(m["responseExp"]), "dlAck": boolOf(m["dlAck"]),
	}
	if ev.Blueprint != nil {
		if u, err := strconv.ParseUint(ev.Blueprint.TypeEUI, 16, 64); err == nil {
			out["typeEui"] = u
		}
		var head struct {
			Meta json.RawMessage `json:"meta"`
		}
		if json.Unmarshal([]byte(ev.Blueprint.JSON), &head) == nil && len(head.Meta) > 0 {
			out["meta"] = head.Meta
		}
	}
	if ev.Decoded != nil {
		comps := map[string]any{}
		for _, f := range ev.Decoded.Fields {
			if !f.Hidden {
				comps[f.Name] = map[string]any{"value": f.Value, "unit": f.Unit, "label": f.Label}
			}
		}
		out["components"] = comps
	}
	return json.Marshal(out)
}

func boolOf(v any) bool { b, _ := v.(bool); return b }

// ParseRegister reads the body of the register topic into an end-point.
func ParseRegister(body []byte) (store.EndPoint, error) {
	q, err := decodeObject(body)
	if err != nil {
		return store.EndPoint{}, err
	}
	eui, err := euiOf(q["eui"])
	if err != nil {
		return store.EndPoint{}, fmt.Errorf("eui: %w", err)
	}
	ep := store.EndPoint{EUI: eui.String(), Class: "z", Source: "mqtt"}
	if boolOf(q["bidi"]) {
		ep.Class = "a"
	}
	ep.PreAttach = boolOf(q["preAttach"])
	ep.NwkKey, _ = q["nwkKey"].(string)
	ep.NwkKey = strings.ToUpper(ep.NwkKey)
	ep.AppKey, _ = q["appKey"].(string)
	ep.AppKey = strings.ToUpper(ep.AppKey)
	if v, ok := q["shAddr"]; ok {
		n, ok := v.(json.Number)
		sh, err := strconv.ParseUint(string(n), 10, 16)
		if !ok || err != nil {
			return ep, errors.New("shAddr: want a number from 0 to 65535")
		}
		s := idt.ShortAddr(sh)
		ep.ShAddr = &s
	}
	if v, ok := q["typeEui"]; ok {
		t, err := euiOf(v)
		if err != nil {
			return ep, fmt.Errorf("typeEui: %w", err)
		}
		ep.Blueprint = fmt.Sprintf("%016X", uint64(t))
	}
	return ep, ep.Check()
}

// decodeObject reads a JSON object, numbers as json.Number so that 64-bit EUIs stay exact.
func decodeObject(body []byte) (map[string]any, error) {
	var q map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	err := dec.Decode(&q)
	return q, err
}

// ParseDownlink reads the payload of a downlink topic: data as an array of byte values or
// as hex, and optional format, prio, presched and cnt. cnt is the packet counter of the
// uplink after which the data goes out, which makes the downlink counter dependent. The
// AC chooses the queue ID itself, a queId in the payload is ignored.
func ParseDownlink(body []byte) (store.DownlinkRequest, error) {
	q, err := decodeObject(body)
	if err != nil {
		return store.DownlinkRequest{}, err
	}
	var req store.DownlinkRequest
	switch d := q["data"].(type) {
	case string:
		if _, err := hex.DecodeString(d); err != nil {
			return req, errors.New("data: want hex or an array of byte values")
		}
		req.UserData = []string{strings.ToUpper(d)}
	case []any:
		b := make([]byte, len(d))
		for i, v := range d {
			n, ok := v.(json.Number)
			x, err := strconv.ParseUint(string(n), 10, 8)
			if !ok || err != nil {
				return req, fmt.Errorf("data[%d]: want a byte value", i)
			}
			b[i] = byte(x)
		}
		req.UserData = []string{strings.ToUpper(hex.EncodeToString(b))}
	default:
		return req, errors.New("data missing")
	}
	if n, ok := q["format"].(json.Number); ok {
		x, err := strconv.ParseUint(string(n), 10, 8)
		if err != nil {
			return req, errors.New("format: want 0 to 255")
		}
		f := uint8(x)
		req.Format = &f
	}
	if n, ok := q["prio"].(json.Number); ok {
		x, err := n.Float64()
		if err != nil {
			return req, errors.New("prio: want a number")
		}
		req.Prio = &x
	}
	req.Presched, _ = q["presched"].(bool)
	if n, ok := q["cnt"].(json.Number); ok {
		x, err := strconv.ParseUint(string(n), 10, 32)
		if err != nil {
			return req, errors.New("cnt: want a packet counter")
		}
		req.PacketCnt = []uint64{x}
	}
	return req, nil
}

// euiOf accepts an EUI as JSON integer or as text, upper or lower case.
func euiOf(v any) (idt.EUI64, error) {
	switch x := v.(type) {
	case json.Number:
		u, err := strconv.ParseUint(string(x), 10, 64)
		if err != nil {
			return 0, errors.New("want an unsigned 64 bit integer")
		}
		return idt.EUI64(u), nil
	case string:
		return idt.ParseEUI64(strings.ToUpper(x))
	}
	return 0, errors.New("missing")
}

// handle runs a register, deregister or downlink message.
func (o *Output) handle(topic string, body []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if rest, ok := strings.CutPrefix(topic, o.root+"/"); ok && strings.HasSuffix(rest, "/downlink") && o.cfg.AcceptDownlink {
		eui, err := idt.ParseEUI64(strings.ToUpper(strings.TrimSuffix(rest, "/downlink")))
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT downlink refused", "topic", topic, "err", err)
			return
		}
		req, err := ParseDownlink(body)
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT downlink refused", "epEui", eui.String(), "err", err)
			return
		}
		d, err := o.node.QueueDownlink(ctx, eui.String(), req)
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT downlink failed", "epEui", eui.String(), "err", err)
			return
		}
		o.cfg.Log.Info("downlink over legacy MQTT", "epEui", eui.String(), "queId", d.ID, "state", d.State)
		return
	}
	switch topic {
	case o.root + "/register":
		ep, err := ParseRegister(body)
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT register refused", "err", err)
			return
		}
		if ep.Blueprint != "" {
			if _, err := o.node.Store().Blueprint(ep.Blueprint); err != nil {
				o.cfg.Log.Warn("legacy MQTT register: blueprint not known, no decoding", "epEui", ep.EUI, "typeEui", ep.Blueprint)
				ep.Blueprint = ""
			}
		}
		if _, err := o.node.AddEndPoint(ctx, ep); err != nil {
			o.cfg.Log.Warn("legacy MQTT register failed", "epEui", ep.EUI, "err", err)
			return
		}
		o.cfg.Log.Info("end-point registered over legacy MQTT", "epEui", ep.EUI)
	case o.root + "/deregister":
		q, err := decodeObject(body)
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT deregister refused", "err", err)
			return
		}
		eui, err := euiOf(q["eui"])
		if err != nil {
			o.cfg.Log.Warn("legacy MQTT deregister refused", "err", err)
			return
		}
		if err := o.node.RemoveEndPoint(ctx, eui.String()); err != nil {
			o.cfg.Log.Warn("legacy MQTT deregister failed", "epEui", eui.String(), "err", err)
			return
		}
		o.cfg.Log.Info("end-point removed over legacy MQTT", "epEui", eui.String())
	}
}

// Run connects to the broker and publishes until ctx ends. It reconnects on its own.
func (o *Output) Run(ctx context.Context) error {
	u, err := url.Parse(o.cfg.Broker)
	if err != nil || u.Host == "" {
		return fmt.Errorf("legacy MQTT broker %q: want e.g. mqtt://localhost:1883", o.cfg.Broker)
	}
	cc := autopaho.ClientConfig{
		ServerUrls:                    []*url.URL{u},
		KeepAlive:                     30,
		CleanStartOnInitialConnection: true,
		ReconnectBackoff:              autopaho.NewConstantBackoff(5 * time.Second),
		ConnectUsername:               o.cfg.Username,
		ConnectPassword:               []byte(o.cfg.Password),
		OnConnectionUp: func(cm *autopaho.ConnectionManager, _ *paho.Connack) {
			o.cfg.Log.Info("legacy MQTT connected", "broker", u.Redacted(), "topics", o.root+"/#")
			go func() {
				var subs []paho.SubscribeOptions
				if o.cfg.AcceptRegister {
					subs = append(subs, paho.SubscribeOptions{Topic: o.root + "/register", QoS: 1}, paho.SubscribeOptions{Topic: o.root + "/deregister", QoS: 1})
				}
				if o.cfg.AcceptDownlink {
					subs = append(subs, paho.SubscribeOptions{Topic: o.root + "/+/downlink", QoS: 1})
				}
				if len(subs) > 0 {
					if _, err := cm.Subscribe(ctx, &paho.Subscribe{Subscriptions: subs}); err != nil {
						o.cfg.Log.Warn("legacy MQTT subscribe", "err", err)
					}
				}
				o.publishAll()
			}()
		},
		OnConnectError: func(err error) {
			o.cfg.Log.Warn("legacy MQTT broker not reachable", "broker", u.Redacted(), "err", err)
		},
		ClientConfig: paho.ClientConfig{
			ClientID: o.cfg.ClientID,
			OnPublishReceived: []func(paho.PublishReceived) (bool, error){func(pr paho.PublishReceived) (bool, error) {
				go o.handle(pr.Packet.Topic, pr.Packet.Payload)
				return true, nil
			}},
		},
	}
	cm, err := autopaho.NewConnection(ctx, cc)
	if err != nil {
		return err
	}
	o.publish = func(ctx context.Context, m message) error {
		_, err := cm.Publish(ctx, &paho.Publish{Topic: m.topic, Payload: m.payload, Retain: m.retain, QoS: 1})
		return err
	}
	o.worker(ctx)
	<-cm.Done()
	return nil
}

// worker publishes the queue in order. A message that cannot be sent while the broker is
// away waits for the connection, up to one minute.
func (o *Output) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-o.queue:
			pctx, cancel := context.WithTimeout(ctx, time.Minute)
			err := o.publishWait(pctx, m)
			cancel()
			if err != nil && ctx.Err() == nil {
				o.cfg.Log.Warn("legacy MQTT message not published", "topic", m.topic, "err", err)
			}
		}
	}
}

func (o *Output) publishWait(ctx context.Context, m message) error {
	for {
		err := o.publish(ctx, m)
		if err == nil || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
}
