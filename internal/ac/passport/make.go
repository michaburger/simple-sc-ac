package passport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// The functions in this file make passports, the side of the manufacturer. simple-ac
// does not need them, passport-gen and the tests do.

// EncryptionKey is the manufacturer's view of an AC key-encryption key: the RSA public
// key for RSA-OAEP-256, or the pre-shared AES-256 key for A256KW.
type EncryptionKey struct {
	KID string
	Alg string
	RSA *rsa.PublicKey
	AES []byte
}

// ParseEncryptionKey reads an RSA public key (PEM "PUBLIC KEY", at least MinRSABits) or
// a pre-shared key (64 hex digits) for A256KW.
func ParseEncryptionKey(kid, alg, material string) (EncryptionKey, error) {
	k := EncryptionKey{KID: kid, Alg: alg}
	if strings.TrimSpace(kid) == "" {
		return k, errors.New("passport: a key-encryption key needs a kid")
	}
	switch alg {
	case AlgRSA:
		b, _ := pem.Decode([]byte(material))
		if b == nil || b.Type != "PUBLIC KEY" {
			return k, errors.New("passport: want a PEM PUBLIC KEY")
		}
		pub, err := x509.ParsePKIXPublicKey(b.Bytes)
		if err != nil {
			return k, fmt.Errorf("passport: %w", err)
		}
		r, ok := pub.(*rsa.PublicKey)
		if !ok || r.N.BitLen() < MinRSABits {
			return k, fmt.Errorf("passport: want an RSA public key of at least %d bits", MinRSABits)
		}
		k.RSA = r
	case AlgA256KW:
		b, err := hex.DecodeString(strings.TrimSpace(material))
		if err != nil || len(b) != 32 {
			return k, errors.New("passport: an A256KW key is 64 hex digits")
		}
		k.AES = b
	default:
		return k, fmt.Errorf("passport: algorithm %q, want %s or %s", alg, AlgRSA, AlgA256KW)
	}
	return k, nil
}

// Encryption returns the manufacturer's view of an AC key.
func (k DecryptionKey) Encryption() EncryptionKey {
	e := EncryptionKey{KID: k.KID, Alg: k.Alg, AES: k.AES}
	if k.RSA != nil {
		e.RSA = &k.RSA.PublicKey
	}
	return e
}

// EncryptKeys returns encKeys for the key object {"nwkKey", "appKey"}: a JWE compact
// serialization with A256GCM and the key's kid in the protected header. appKey may be
// empty.
func EncryptKeys(k EncryptionKey, nwkKey, appKey string) (string, error) {
	obj := map[string]string{"nwkKey": nwkKey}
	if appKey != "" {
		obj["appKey"] = appKey
	}
	plain, _ := json.Marshal(obj)
	return EncryptRaw(k, plain)
}

// EncryptRaw encrypts any content as encKeys, for test files with broken key objects.
func EncryptRaw(k EncryptionKey, plain []byte) (string, error) {
	var rcpt jose.Recipient
	switch {
	case k.Alg == AlgRSA && k.RSA != nil:
		rcpt = jose.Recipient{Algorithm: jose.RSA_OAEP_256, Key: k.RSA, KeyID: k.KID}
	case k.Alg == AlgA256KW && len(k.AES) == 32:
		rcpt = jose.Recipient{Algorithm: jose.A256KW, Key: k.AES, KeyID: k.KID}
	default:
		return "", errors.New("passport: incomplete key-encryption key")
	}
	enc, err := jose.NewEncrypter(jose.A256GCM, rcpt, nil)
	if err != nil {
		return "", err
	}
	o, err := enc.Encrypt(plain)
	if err != nil {
		return "", err
	}
	return o.CompactSerialize()
}

// Sign returns the record for one end-point: the payload (a passport document with one
// type and one end-point) as JWS compact serialization with ES256, iat and, if chain is
// not empty, x5c in the protected header.
func Sign(payload []byte, key *ecdsa.PrivateKey, iat time.Time, chain ...*x509.Certificate) (string, error) {
	if key == nil || key.Curve != elliptic.P256() {
		return "", errors.New("passport: want an ECDSA P-256 key for ES256")
	}
	opts := (&jose.SignerOptions{}).WithHeader("iat", iat.Unix())
	if len(chain) > 0 {
		x5c := make([]string, len(chain))
		for i, c := range chain {
			x5c[i] = base64.StdEncoding.EncodeToString(c.Raw)
		}
		opts = opts.WithHeader("x5c", x5c)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, opts)
	if err != nil {
		return "", err
	}
	o, err := s.Sign(payload)
	if err != nil {
		return "", err
	}
	return o.CompactSerialize()
}

// File returns a delivered passport file with the given records.
func File(version string, records []string) ([]byte, error) {
	if records == nil {
		records = []string{}
	}
	return json.MarshalIndent(map[string]any{"version": version, "passports": records}, "", "  ")
}
