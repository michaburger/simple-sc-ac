package node

import (
	"fmt"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/proto/schema"
)

// pendingUplink collects the same uplink from several Service Centers.
type pendingUplink struct {
	sc       string // the Service Center that delivered it first
	msg      map[string]any
	stations []any
}

// multiSC reports whether an end-point is registered at more than one Service Center.
func (n *Node) multiSC(eui string) bool {
	regs, _ := n.cfg.Store.Registrations(eui)
	k := 0
	for _, r := range regs {
		if r.State == "registered" {
			k++
		}
	}
	return k > 1
}

// collect holds an uplink of an end-point registered at several Service Centers for
// the deduplication window. The same uplink from another Service Center within the
// window adds its receptions. After the window the uplink goes on once, with the
// receptions of all networks.
func (n *Node) collect(sc string, msg map[string]any) {
	ep := euiText(msg["epEui"])
	cnt, _ := schema.AsInt64(msg["packetCnt"])
	key := fmt.Sprintf("%s/%d", ep, cnt)
	stations, _ := msg["baseStations"].([]any)
	n.dedupMu.Lock()
	defer n.dedupMu.Unlock()
	if p, ok := n.pending[key]; ok {
		p.stations = append(p.stations, stations...)
		n.cfg.Log.Info("uplink also received through", "sc", sc, "epEui", ep, "packetCnt", cnt, "first", p.sc)
		return
	}
	p := &pendingUplink{sc: sc, msg: msg, stations: append([]any(nil), stations...)}
	n.pending[key] = p
	time.AfterFunc(n.cfg.DedupWindow, func() {
		n.dedupMu.Lock()
		delete(n.pending, key)
		n.dedupMu.Unlock()
		merged := make(map[string]any, len(p.msg))
		for k, v := range p.msg {
			merged[k] = v
		}
		merged["baseStations"] = p.stations
		n.accept(p.sc, merged)
	})
}
