package store

import (
	"database/sql"
	"errors"
	"time"
)

// Blueprint is a stored blueprint. JSON is the text as it was added.
type Blueprint struct {
	TypeEUI string
	JSON    string
	Source  string // manual or passport
	Created time.Time
}

// PutBlueprint creates or replaces a blueprint.
func (s *Store) PutBlueprint(b Blueprint) error {
	if b.Source == "" {
		b.Source = "manual"
	}
	_, err := s.db.Exec(`INSERT INTO blueprint (type_eui, json, source, created_ns) VALUES (?, ?, ?, ?)
		ON CONFLICT (type_eui) DO UPDATE SET json = excluded.json, source = excluded.source, created_ns = excluded.created_ns`,
		b.TypeEUI, b.JSON, b.Source, now())
	return err
}

// Blueprint returns one blueprint.
func (s *Store) Blueprint(typeEUI string) (Blueprint, error) {
	var b Blueprint
	var ns int64
	err := s.db.QueryRow(`SELECT type_eui, json, source, created_ns FROM blueprint WHERE type_eui = ?`, typeEUI).Scan(&b.TypeEUI, &b.JSON, &b.Source, &ns)
	if errors.Is(err, sql.ErrNoRows) {
		return b, ErrNotFound
	}
	b.Created = time.Unix(0, ns).UTC()
	return b, err
}

// Blueprints lists all blueprints by typeEui.
func (s *Store) Blueprints() ([]Blueprint, error) {
	rows, err := s.db.Query(`SELECT type_eui, json, source, created_ns FROM blueprint ORDER BY type_eui`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Blueprint
	for rows.Next() {
		var b Blueprint
		var ns int64
		if err := rows.Scan(&b.TypeEUI, &b.JSON, &b.Source, &ns); err != nil {
			return nil, err
		}
		b.Created = time.Unix(0, ns).UTC()
		out = append(out, b)
	}
	return out, rows.Err()
}

// DeleteBlueprint removes a blueprint. End-points that use it are no longer decoded.
func (s *Store) DeleteBlueprint(typeEUI string) error {
	res, err := s.db.Exec(`DELETE FROM blueprint WHERE type_eui = ?`, typeEUI)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDecoded records the decoded values (JSON) of an uplink, or why decoding failed.
func (s *Store) SetDecoded(id int64, decoded, errText string) error {
	_, err := s.db.Exec(`UPDATE uplink SET decoded = ?, decode_error = ? WHERE id = ?`, decoded, errText, id)
	return err
}

// SetNote sets the note of an uplink, see NoteEmpty.
func (s *Store) SetNote(id int64, note string) error {
	_, err := s.db.Exec(`UPDATE uplink SET note = ? WHERE id = ?`, note, id)
	return err
}

// EndPointsWithBlueprint returns the EUIs of the end-points decoded with a blueprint.
func (s *Store) EndPointsWithBlueprint(typeEUI string) ([]string, error) {
	rows, err := s.db.Query(`SELECT ep_eui FROM end_point WHERE blueprint = ? ORDER BY ep_eui`, typeEUI)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// SetEndPointBlueprint sets the blueprint of an end-point, empty for none.
func (s *Store) SetEndPointBlueprint(eui, typeEUI string) error {
	res, err := s.db.Exec(`UPDATE end_point SET blueprint = ? WHERE ep_eui = ?`, typeEUI, eui)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
