package node

import (
	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// UplinkEvent is an uplink as the outputs get it.
type UplinkEvent struct {
	SC       string
	EndPoint store.EndPoint
	// Msg is the SCACI ulData as received: EUIs as uint64, userData as bytes.
	Msg map[string]any
	// Duplicate is set for an uplink the AC has already received, e.g. through a second
	// Service Center.
	Duplicate bool
	Blueprint *store.Blueprint   // nil: not decoded with a blueprint
	Decoded   *blueprint.Decoded // nil: not decoded
}

// Output gets what the AC receives, e.g. an MQTT output. The calls come from the
// connections to the Service Centers and must not block for long.
type Output interface {
	Uplink(UplinkEvent)
	// EndPointChanged tells that an end-point was added, removed, registered or changed
	// its status. The output reads what it needs from the store.
	EndPointChanged(eui string)
}

// AddOutput adds an output. Call it before Run.
func (n *Node) AddOutput(o Output) {
	n.mu.Lock()
	n.outputs = append(n.outputs, o)
	n.mu.Unlock()
}

func (n *Node) outs() []Output {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]Output(nil), n.outputs...)
}

func (n *Node) emitUplink(ev UplinkEvent) {
	for _, o := range n.outs() {
		o.Uplink(ev)
	}
}

func (n *Node) emitChanged(eui string) {
	for _, o := range n.outs() {
		o.EndPointChanged(eui)
	}
}

// Store returns the store, for outputs.
func (n *Node) Store() *store.Store { return n.cfg.Store }
