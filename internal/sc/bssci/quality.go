package bssci

import (
	"sync"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
)

// Detection of a base station that reports the same eqSnr in every reception, whatever
// the end-point and the radio conditions. Some base stations do that. simple-sc stores and
// forwards the value unchanged, it only flags the base station, so that a user does not
// read link quality from it.
const (
	eqSnrWindow    = 20        // last receptions per base station that are compared
	eqSnrMinEPs    = 3         // different end-points needed among them
	eqSnrWarnEvery = time.Hour // at most one WARN per base station in this time
)

type quality struct {
	mu sync.Mutex
	bs map[string]*eqSnrRing
}

type eqSnrRing struct {
	eps      [eqSnrWindow]string
	vals     [eqSnrWindow]float64
	n, next  int
	constant bool
	warned   time.Time
}

func newQuality() *quality { return &quality{bs: map[string]*eqSnrRing{}} }

// observe adds the eqSnr of one reception. set is true when the base station is flagged
// by this reception and a WARN is due, cleared when a differing value ends the flag.
func (q *quality) observe(bs, ep string, v float64, now time.Time) (set, cleared bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	r := q.bs[bs]
	if r == nil {
		r = &eqSnrRing{}
		q.bs[bs] = r
	}
	r.eps[r.next], r.vals[r.next] = ep, v
	r.next = (r.next + 1) % eqSnrWindow
	if r.n < eqSnrWindow {
		r.n++
	}
	constant := r.n == eqSnrWindow
	eps := map[string]bool{}
	for i := 0; constant && i < r.n; i++ {
		constant = r.vals[i] == r.vals[0]
		eps[r.eps[i]] = true
	}
	constant = constant && len(eps) >= eqSnrMinEPs
	switch {
	case constant && !r.constant:
		r.constant = true
		if r.warned.IsZero() || now.Sub(r.warned) >= eqSnrWarnEvery {
			r.warned = now
			return true, false
		}
	case !constant && r.constant:
		r.constant = false
		return false, true
	}
	return false, false
}

// constant reports whether the base station is flagged.
func (q *quality) constant(bs string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	r := q.bs[bs]
	return r != nil && r.constant
}

// EqSnrConstant reports whether the last receptions of a base station, from several
// end-points, all carried the same eqSnr. The flag lives in memory and starts clear.
func (s *Server) EqSnrConstant(bsEui string) bool { return s.quality.constant(bsEui) }

// observeReception feeds the reception quality check with one reception.
func (sess *Session) observeReception(epEui string, rec registry.Reception) {
	v, ok := rec.Extra["eqSnr"]
	if !ok {
		return
	}
	eq := num(v)
	set, cleared := sess.srv.quality.observe(sess.BSEui, epEui, eq, time.Now())
	switch {
	case set:
		sess.log.Warn("base station reports the same eqSnr in every reception, it does not reflect the link quality",
			"eqSnr", eq, "receptions", eqSnrWindow)
	case cleared:
		sess.log.Info("base station reports varying eqSnr again")
	}
}
