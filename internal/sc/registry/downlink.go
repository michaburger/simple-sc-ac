package registry

import (
	"database/sql"
	"encoding/json"
	"errors"
)

// Downlink is one downlink an Application Center queued, and where it went.
type Downlink struct {
	ID        int64          `json:"queId"` // queue ID towards the base station
	ACEui     string         `json:"acEui"`
	ACQueID   int64          `json:"acQueId"`
	EPEui     string         `json:"epEui"`
	BSEui     string         `json:"bsEui"`
	State     string         `json:"state"` // queued, sent, expired, invalid, revoked, failed
	CreatedNs int64          `json:"createdNs"`
	UpdatedNs int64          `json:"updatedNs"`
	Result    map[string]any `json:"result,omitempty"`
	// ErrorCode and Error are the POSIX code and the message of a refused request (failed).
	ErrorCode int64  `json:"errorCode,omitempty"`
	Error     string `json:"error,omitempty"`
}

// AddDownlink stores a queued downlink and returns its queue ID towards the base station.
func (r *Registry) AddDownlink(d Downlink) (int64, error) {
	t := now()
	res, err := r.db.Exec(`INSERT INTO downlink (ac_eui, ac_que_id, ep_eui, bs_eui, state, created_ns, updated_ns) VALUES (?, ?, ?, ?, 'queued', ?, ?)`,
		d.ACEui, d.ACQueID, d.EPEui, d.BSEui, t, t)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const dlCols = `id, ac_eui, ac_que_id, ep_eui, bs_eui, state, created_ns, updated_ns, result, error_code, error_message`

func scanDL(s scanner) (Downlink, error) {
	var d Downlink
	var result string
	err := s.Scan(&d.ID, &d.ACEui, &d.ACQueID, &d.EPEui, &d.BSEui, &d.State, &d.CreatedNs, &d.UpdatedNs, &result, &d.ErrorCode, &d.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	if err == nil && result != "" && result != "{}" {
		_ = json.Unmarshal([]byte(result), &d.Result)
	}
	return d, err
}

// Downlink returns a downlink by its queue ID towards the base station.
func (r *Registry) Downlink(id int64) (Downlink, error) {
	return scanDL(r.db.QueryRow(`SELECT `+dlCols+` FROM downlink WHERE id = ?`, id))
}

// QueuedDownlink returns the newest downlink still queued with the queue ID of an AC.
func (r *Registry) QueuedDownlink(acEui, epEui string, acQueID int64) (Downlink, error) {
	return scanDL(r.db.QueryRow(`SELECT `+dlCols+` FROM downlink WHERE ac_eui = ? AND ep_eui = ? AND ac_que_id = ? AND state = 'queued' ORDER BY id DESC LIMIT 1`,
		acEui, epEui, acQueID))
}

// QueuedAt returns the downlinks still queued at a base station.
func (r *Registry) QueuedAt(bsEui string) ([]Downlink, error) {
	rows, err := r.db.Query(`SELECT `+dlCols+` FROM downlink WHERE bs_eui = ? AND state = 'queued' ORDER BY id`, bsEui)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Downlink
	for rows.Next() {
		d, err := scanDL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDownlinkState records a new state and the result fields.
func (r *Registry) SetDownlinkState(id int64, state string, result map[string]any) error {
	data := []byte("{}")
	if result != nil {
		var err error
		if data, err = json.Marshal(result); err != nil {
			return err
		}
	}
	_, err := r.db.Exec(`UPDATE downlink SET state = ?, result = ?, updated_ns = ? WHERE id = ?`, state, string(data), now(), id)
	return err
}

// FailDownlink marks a queued downlink as refused, with the POSIX code and the message.
func (r *Registry) FailDownlink(id, code int64, message string) error {
	_, err := r.db.Exec(`UPDATE downlink SET state = 'failed', error_code = ?, error_message = ?, updated_ns = ? WHERE id = ?`, code, message, now(), id)
	return err
}

// AddFailedDownlink stores a downlink request that was refused before it reached a base
// station. BSEui is the requested base station, if any.
func (r *Registry) AddFailedDownlink(d Downlink, code int64, message string) error {
	t := now()
	_, err := r.db.Exec(`INSERT INTO downlink (ac_eui, ac_que_id, ep_eui, bs_eui, state, created_ns, updated_ns, error_code, error_message) VALUES (?, ?, ?, ?, 'failed', ?, ?, ?, ?)`,
		d.ACEui, d.ACQueID, d.EPEui, d.BSEui, t, t, code, message)
	return err
}

// Downlinks returns the newest downlinks, optionally of one end-point.
func (r *Registry) Downlinks(ep string, limit int) ([]Downlink, error) {
	q, args := `SELECT `+dlCols+` FROM downlink`, []any{}
	if ep != "" {
		q += ` WHERE ep_eui = ?`
		args = append(args, ep)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := r.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Downlink
	for rows.Next() {
		d, err := scanDL(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Receptions returns the last reception of an end-point at each base station, the newest
// first, and among receptions in the same second the best SNR first.
func (r *Registry) Receptions(ep string) ([]Reception, error) {
	rows, err := r.db.Query(`SELECT bs_eui, rx_ns, COALESCE(snr, 0), COALESCE(rssi, 0) FROM ep_reception WHERE ep_eui = ? ORDER BY rx_ns / 1000000000 DESC, snr DESC`, ep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Reception
	for rows.Next() {
		var rc Reception
		if err := rows.Scan(&rc.BSEui, &rc.RxNs, &rc.SNR, &rc.RSSI); err != nil {
			return nil, err
		}
		out = append(out, rc)
	}
	return out, rows.Err()
}
