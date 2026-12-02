package passport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

// Kinds of trust entries.
const (
	KindKey    = "key"    // a manufacturer's verification key, exchanged out of band
	KindAnchor = "anchor" // a trust anchor for the certificate chain in x5c
)

// TrustEntry is one thing a passport signature may be verified against (clause 6).
type TrustEntry struct {
	Name string
	Kind string
	Key  *ecdsa.PublicKey  // KindKey: P-256 public key, for ES256
	Cert *x509.Certificate // KindAnchor
	// Fingerprint is the SHA-256 of the DER public key (KindKey) or of the DER
	// certificate (KindAnchor), upper case hex, to compare with the manufacturer.
	Fingerprint string
}

// Trust is the set of entries the AC verifies passport signatures against. A key known
// only from the x5c header of a record is never trusted.
type Trust struct {
	Entries []TrustEntry
}

// ParseTrustEntry reads a PEM block: "PUBLIC KEY" for a manufacturer verification key,
// which has to be an ECDSA P-256 key, or "CERTIFICATE" for a trust anchor.
func ParseTrustEntry(name string, data []byte) (TrustEntry, error) {
	e := TrustEntry{Name: strings.TrimSpace(name)}
	if e.Name == "" {
		return e, errors.New("passport: a trust entry needs a name")
	}
	block, rest := pem.Decode(data)
	if block == nil {
		return e, errors.New("passport: no PEM block found")
	}
	if extra, _ := pem.Decode(rest); extra != nil {
		return e, errors.New("passport: one PEM block per entry")
	}
	sum := sha256.Sum256(block.Bytes)
	e.Fingerprint = strings.ToUpper(hex.EncodeToString(sum[:]))
	switch block.Type {
	case "PUBLIC KEY":
		pub, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return e, fmt.Errorf("passport: public key: %w", err)
		}
		k, ok := pub.(*ecdsa.PublicKey)
		if !ok || k.Curve != elliptic.P256() {
			return e, errors.New("passport: a manufacturer verification key is an ECDSA P-256 key (ES256)")
		}
		e.Kind, e.Key = KindKey, k
	case "CERTIFICATE":
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return e, fmt.Errorf("passport: certificate: %w", err)
		}
		e.Kind, e.Cert = KindAnchor, c
	default:
		return e, fmt.Errorf("passport: PEM block %q: want PUBLIC KEY or CERTIFICATE", block.Type)
	}
	return e, nil
}

// Add parses and adds an entry.
func (t *Trust) Add(name string, data []byte) error {
	e, err := ParseTrustEntry(name, data)
	if err != nil {
		return err
	}
	t.Entries = append(t.Entries, e)
	return nil
}

func (t *Trust) keys() []TrustEntry    { return t.of(KindKey) }
func (t *Trust) anchors() []TrustEntry { return t.of(KindAnchor) }

func (t *Trust) of(kind string) []TrustEntry {
	if t == nil {
		return nil
	}
	var out []TrustEntry
	for _, e := range t.Entries {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}
