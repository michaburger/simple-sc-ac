package store

import (
	"database/sql"
	"errors"
)

// Decoder is the payload decoder of an end-point other than a blueprint.
type Decoder struct {
	Name string `json:"decoder"` // oms
	// OMSKey is the AES-128 key of the meter, upper case hex. Never returned or logged.
	OMSKey string `json:"-"`
	// OMSAddress is the meter address (ID-MAN-VV-TT) for telegrams without one.
	OMSAddress string `json:"omsAddress,omitempty"`
}

// KeySet tells whether a key is stored, for views that must not show the key.
func (d Decoder) KeySet() bool { return d.OMSKey != "" }

// SetDecoder sets the decoder of an end-point, a Decoder without Name removes it.
func (s *Store) SetDecoder(eui string, d Decoder) error {
	if _, err := s.EndPoint(eui); err != nil {
		return err
	}
	if d.Name == "" {
		_, err := s.db.Exec(`DELETE FROM ep_decoder WHERE ep_eui = ?`, eui)
		return err
	}
	_, err := s.db.Exec(`INSERT INTO ep_decoder (ep_eui, decoder, oms_key, oms_address) VALUES (?, ?, ?, ?)
		ON CONFLICT (ep_eui) DO UPDATE SET decoder = excluded.decoder, oms_key = excluded.oms_key, oms_address = excluded.oms_address`,
		eui, d.Name, d.OMSKey, d.OMSAddress)
	return err
}

// Decoder returns the decoder of an end-point, ErrNotFound if it has none.
func (s *Store) Decoder(eui string) (Decoder, error) {
	var d Decoder
	err := s.db.QueryRow(`SELECT decoder, oms_key, oms_address FROM ep_decoder WHERE ep_eui = ?`, eui).Scan(&d.Name, &d.OMSKey, &d.OMSAddress)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}
