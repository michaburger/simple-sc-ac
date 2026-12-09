package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// DownlinkRequest is what the AC sends down for an end-point.
type DownlinkRequest struct {
	// UserData holds one payload as hex, or one per entry of PacketCnt.
	UserData []string `json:"userData"`
	// PacketCnt makes the downlink counter dependent: UserData[i] goes out only in the
	// window after the uplink with counter PacketCnt[i].
	PacketCnt    []uint64 `json:"packetCnt,omitempty"`
	Format       *uint8   `json:"format,omitempty"`
	Prio         *float64 `json:"prio,omitempty"`
	BSEui        string   `json:"bsEui,omitempty"`
	ResponseExp  bool     `json:"responseExp,omitempty"`
	ResponsePrio bool     `json:"responsePrio,omitempty"`
	DlWindReq    bool     `json:"dlWindReq,omitempty"`
	ExpOnly      bool     `json:"expOnly,omitempty"`
	// Presched queues the downlink at the Service Center at once. Without it the AC
	// holds it until the next uplink that opens a downlink window.
	Presched bool `json:"presched,omitempty"`
	// SC names the Service Center, default the one of the last uplink.
	SC string `json:"serviceCenter,omitempty"`
}

// Downlink is one downlink and what became of it.
type Downlink struct {
	ID      int64           `json:"queId"`
	EPEui   string          `json:"epEui"`
	SC      string          `json:"serviceCenter"`
	State   string          `json:"state"`
	Request DownlinkRequest `json:"request"`
	// DlClass is the class the downlink is sent as. This version sends class A only.
	DlClass string         `json:"dlClass"`
	Result  map[string]any `json:"result,omitempty"`
	Error   string         `json:"error,omitempty"`
	// Warning is set when the downlink is taken but not delivered as asked, e.g. class A
	// delivery for a class b or c end-point.
	Warning string `json:"warning,omitempty"`
	// Ack is set for the states acknowledged and unacknowledged.
	Ack       *DownlinkAck `json:"ack,omitempty"`
	CreatedNs int64        `json:"createdNs"`
	UpdatedNs int64        `json:"updatedNs"`
}

// DownlinkAck is what decided the acknowledgement state of a class A downlink.
type DownlinkAck struct {
	// By is "dlAck" (the flag of the next uplink) or "dlRxAck" (a DL RX acknowledge).
	By string `json:"by"`
	// PacketCnt is the packet counter of the uplink that carried the acknowledgement.
	PacketCnt  int64 `json:"packetCnt"`
	ReceivedNs int64 `json:"receivedNs"`
}

// AddDownlink stores a new downlink and returns its queue ID. warning is kept with it,
// empty for none.
func (s *Store) AddDownlink(ep, state string, req DownlinkRequest, warning string) (int64, error) {
	data, err := json.Marshal(req)
	if err != nil {
		return 0, err
	}
	t := now()
	res, err := s.db.Exec(`INSERT INTO downlink (ep_eui, state, request, warning, created_ns, updated_ns) VALUES (?, ?, ?, ?, ?, ?)`, ep, state, string(data), warning, t, t)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetDownlink records the state, the Service Center, the result fields and an error.
func (s *Store) SetDownlink(id int64, state, sc string, result map[string]any, errText string) error {
	data := []byte("{}")
	if result != nil {
		var err error
		if data, err = json.Marshal(result); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`UPDATE downlink SET state = ?, sc_name = CASE WHEN ? = '' THEN sc_name ELSE ? END, result = ?, error = ?, updated_ns = ? WHERE id = ?`,
		state, sc, sc, string(data), errText, now(), id)
	return err
}

const dlCols = `id, ep_eui, sc_name, state, request, result, error, warning, ack_by, ack_packet_cnt, ack_ns, created_ns, updated_ns`

func scanDL(r scanner) (Downlink, error) {
	var d Downlink
	var req, res string
	var ack DownlinkAck
	err := r.Scan(&d.ID, &d.EPEui, &d.SC, &d.State, &req, &res, &d.Error, &d.Warning, &ack.By, &ack.PacketCnt, &ack.ReceivedNs, &d.CreatedNs, &d.UpdatedNs)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err != nil {
		return d, err
	}
	d.DlClass = "a"
	if ack.By != "" {
		d.Ack = &ack
	}
	_ = json.Unmarshal([]byte(req), &d.Request)
	if res != "" && res != "{}" {
		_ = json.Unmarshal([]byte(res), &d.Result)
	}
	return d, nil
}

// Downlink returns one downlink.
func (s *Store) Downlink(id int64) (Downlink, error) {
	return scanDL(s.db.QueryRow(`SELECT `+dlCols+` FROM downlink WHERE id = ?`, id))
}

// Downlinks returns the newest downlinks, optionally of one end-point and in one state.
func (s *Store) Downlinks(ep, state string, limit int) ([]Downlink, error) {
	q, args := `SELECT `+dlCols+` FROM downlink WHERE 1 = 1`, []any{}
	if ep != "" {
		q += ` AND ep_eui = ?`
		args = append(args, ep)
	}
	if state != "" {
		q += ` AND state = ?`
		args = append(args, state)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Downlink{}
	for rows.Next() {
		d, err := scanDL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SentDownlink returns the newest downlink of an end-point in state sent whose result is
// class A ('a' or no dlClass) with this packet counter, and that was sent at or after
// since (the start of the session). ErrNotFound if there is none.
func (s *Store) SentDownlink(ep string, packetCnt, since int64) (Downlink, error) {
	rows, err := s.db.Query(`SELECT `+dlCols+` FROM downlink WHERE ep_eui = ? AND state = 'sent' AND updated_ns >= ? ORDER BY id DESC`, ep, since)
	if err != nil {
		return Downlink{}, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDL(rows)
		if err != nil {
			return d, err
		}
		if c, ok := d.Result["dlClass"]; ok && c != "a" {
			continue
		}
		if n, ok := d.Result["packetCnt"].(float64); ok && int64(n) == packetCnt {
			return d, nil
		}
	}
	if err := rows.Err(); err != nil {
		return Downlink{}, err
	}
	return Downlink{}, ErrNotFound
}

// AckDownlink sets a sent downlink to acknowledged or unacknowledged. It returns false
// if the downlink is no longer sent: the first acknowledgement sets the state, a second
// one changes nothing.
func (s *Store) AckDownlink(id int64, acked bool, by string, packetCnt int64) (bool, error) {
	state := "unacknowledged"
	if acked {
		state = "acknowledged"
	}
	t := now()
	res, err := s.db.Exec(`UPDATE downlink SET state = ?, ack_by = ?, ack_packet_cnt = ?, ack_ns = ?, updated_ns = ? WHERE id = ? AND state = 'sent'`,
		state, by, packetCnt, t, t, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ClaimHeldDownlink takes the oldest downlink the AC holds for an end-point, created
// before the time before (Unix ns), and sets it to pending in the same statement, so that
// two uplinks never release the same downlink.
func (s *Store) ClaimHeldDownlink(ep string, before int64) (Downlink, error) {
	return scanDL(s.db.QueryRow(`UPDATE downlink SET state = 'pending', updated_ns = ? WHERE id =
		(SELECT id FROM downlink WHERE ep_eui = ? AND state = 'held' AND created_ns < ? ORDER BY id LIMIT 1)
		RETURNING `+dlCols, now(), ep, before))
}

// DLReport is a DL RX acknowledge, status or statistics report.
type DLReport struct {
	ID         int64          `json:"id"`
	EPEui      string         `json:"epEui"`
	SC         string         `json:"serviceCenter"`
	Command    string         `json:"command"`
	Report     map[string]any `json:"report"`
	ReceivedNs int64          `json:"receivedNs"`
}

// AddDLReport stores a report.
func (s *Store) AddDLReport(r DLReport) error {
	data, err := json.Marshal(r.Report)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO dl_report (ep_eui, sc_name, command, report, received_ns) VALUES (?, ?, ?, ?, ?)`, r.EPEui, r.SC, r.Command, string(data), now())
	return err
}

// DLReports returns the newest reports of an end-point.
func (s *Store) DLReports(ep string, limit int) ([]DLReport, error) {
	rows, err := s.db.Query(`SELECT id, ep_eui, sc_name, command, report, received_ns FROM dl_report WHERE ep_eui = ? ORDER BY id DESC LIMIT ?`, ep, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DLReport{}
	for rows.Next() {
		var r DLReport
		var rep string
		if err := rows.Scan(&r.ID, &r.EPEui, &r.SC, &r.Command, &rep, &r.ReceivedNs); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(rep), &r.Report)
		out = append(out, r)
	}
	return out, rows.Err()
}
