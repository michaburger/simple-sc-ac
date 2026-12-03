package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrExists is returned when an entry with the same name exists already.
var ErrExists = errors.New("store: exists already")

// ManufacturerKey is a manufacturer verification key or a trust anchor for passport
// signatures. The PEM is checked by the caller before it is stored.
type ManufacturerKey struct {
	Name    string
	Kind    string // "key" or "anchor"
	PEM     string
	Created time.Time
}

// AddManufacturerKey stores a new entry. An existing name is not replaced, remove it
// first, so that a trust entry is never changed by accident.
func (s *Store) AddManufacturerKey(k ManufacturerKey) error {
	_, err := s.db.Exec(`INSERT INTO manufacturer_key (name, kind, pem, created_ns) VALUES (?, ?, ?, ?)`, k.Name, k.Kind, k.PEM, now())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// ManufacturerKeys lists all entries by name.
func (s *Store) ManufacturerKeys() ([]ManufacturerKey, error) {
	rows, err := s.db.Query(`SELECT name, kind, pem, created_ns FROM manufacturer_key ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ManufacturerKey
	for rows.Next() {
		var k ManufacturerKey
		var ns int64
		if err := rows.Scan(&k.Name, &k.Kind, &k.PEM, &ns); err != nil {
			return nil, err
		}
		k.Created = time.Unix(0, ns).UTC()
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeleteManufacturerKey removes an entry.
func (s *Store) DeleteManufacturerKey(name string) error {
	res, err := s.db.Exec(`DELETE FROM manufacturer_key WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PassportIAT returns the iat of the passport record last accepted for an end-point.
func (s *Store) PassportIAT(eui string) (time.Time, bool, error) {
	var ns int64
	err := s.db.QueryRow(`SELECT iat_ns FROM passport_iat WHERE ep_eui = ?`, eui).Scan(&ns)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return time.Unix(0, ns).UTC(), true, nil
}

// SetPassportIAT records the iat of an accepted passport record. It never moves the
// stored value back.
func (s *Store) SetPassportIAT(eui string, iat time.Time) error {
	_, err := s.db.Exec(`INSERT INTO passport_iat (ep_eui, iat_ns) VALUES (?, ?)
		ON CONFLICT (ep_eui) DO UPDATE SET iat_ns = MAX(iat_ns, excluded.iat_ns)`, eui, iat.UnixNano())
	return err
}

// PassportKey is a key-encryption key of the AC for the encKeys of passports: an RSA
// private key (PEM) for RSA-OAEP-256, or a pre-shared AES-256 key (hex) for A256KW. The
// material is checked by the caller before it is stored.
type PassportKey struct {
	KID      string
	Alg      string
	Material string
	Created  time.Time
}

// AddPassportKey stores a new key. An existing kid is not replaced.
func (s *Store) AddPassportKey(k PassportKey) error {
	_, err := s.db.Exec(`INSERT INTO passport_key (kid, alg, material, created_ns) VALUES (?, ?, ?, ?)`, k.KID, k.Alg, k.Material, now())
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// PassportKeys lists all keys by kid.
func (s *Store) PassportKeys() ([]PassportKey, error) {
	rows, err := s.db.Query(`SELECT kid, alg, material, created_ns FROM passport_key ORDER BY kid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PassportKey
	for rows.Next() {
		var k PassportKey
		var ns int64
		if err := rows.Scan(&k.KID, &k.Alg, &k.Material, &ns); err != nil {
			return nil, err
		}
		k.Created = time.Unix(0, ns).UTC()
		out = append(out, k)
	}
	return out, rows.Err()
}

// DeletePassportKey removes a key.
func (s *Store) DeletePassportKey(kid string) error {
	res, err := s.db.Exec(`DELETE FROM passport_key WHERE kid = ?`, kid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PassportImport is one import of a passport file. Report is JSON.
type PassportImport struct {
	ID       int64
	Name     string
	Created  time.Time
	Accepted int
	Rejected int
	Report   []byte
}

// AddPassportImport records an import and returns its id.
func (s *Store) AddPassportImport(p PassportImport) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO passport_import (name, created_ns, accepted, rejected, report) VALUES (?, ?, ?, ?, ?)`,
		p.Name, now(), p.Accepted, p.Rejected, string(p.Report))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PassportImports returns the newest imports without their reports.
func (s *Store) PassportImports(limit int) ([]PassportImport, error) {
	rows, err := s.db.Query(`SELECT id, name, created_ns, accepted, rejected FROM passport_import ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PassportImport
	for rows.Next() {
		var p PassportImport
		var ns int64
		if err := rows.Scan(&p.ID, &p.Name, &ns, &p.Accepted, &p.Rejected); err != nil {
			return nil, err
		}
		p.Created = time.Unix(0, ns).UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

// PassportImportByID returns one import with its report.
func (s *Store) PassportImportByID(id int64) (PassportImport, error) {
	var p PassportImport
	var ns int64
	var report string
	err := s.db.QueryRow(`SELECT id, name, created_ns, accepted, rejected, report FROM passport_import WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &ns, &p.Accepted, &p.Rejected, &report)
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	p.Created = time.Unix(0, ns).UTC()
	p.Report = []byte(report)
	return p, err
}
