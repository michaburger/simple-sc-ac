package passport

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/go-jose/go-jose/v4"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport/jsonschema"
)

// Key-management algorithms for encKeys (clause 5).
const (
	AlgRSA    = "RSA-OAEP-256" // the AC's own RSA key pair, the manufacturer gets the public key
	AlgA256KW = "A256KW"       // a pre-shared AES-256 key-encryption key
)

// MinRSABits is the smallest RSA modulus accepted for a key-encryption key (clause 5).
const MinRSABits = 3072

// DecryptionKey is a key-encryption key held by the AC, selected by its kid.
type DecryptionKey struct {
	KID string
	Alg string
	RSA *rsa.PrivateKey // AlgRSA
	AES []byte          // AlgA256KW, 32 bytes
}

// Keys is the key material of one end-point, upper case hex. Never log it.
type Keys struct {
	NwkKey string
	AppKey string // empty without application-layer cryptography
}

// NewRSAKey generates an RSA key pair of MinRSABits for RSA-OAEP-256.
func NewRSAKey(kid string) (DecryptionKey, error) {
	if strings.TrimSpace(kid) == "" {
		return DecryptionKey{}, errors.New("passport: a key needs a kid")
	}
	k, err := rsa.GenerateKey(rand.Reader, MinRSABits)
	if err != nil {
		return DecryptionKey{}, err
	}
	return DecryptionKey{KID: kid, Alg: AlgRSA, RSA: k}, nil
}

// ParseDecryptionKey reads a key as Material writes it: a PKCS #8 private key in PEM for
// RSA-OAEP-256, 64 hex digits for A256KW.
func ParseDecryptionKey(kid, alg, material string) (DecryptionKey, error) {
	k := DecryptionKey{KID: strings.TrimSpace(kid), Alg: alg}
	if k.KID == "" {
		return k, errors.New("passport: a key needs a kid")
	}
	switch alg {
	case AlgRSA:
		block, _ := pem.Decode([]byte(material))
		if block == nil || block.Type != "PRIVATE KEY" {
			return k, errors.New("passport: want a PKCS #8 private key in PEM (PRIVATE KEY)")
		}
		priv, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return k, fmt.Errorf("passport: private key: %w", err)
		}
		r, ok := priv.(*rsa.PrivateKey)
		if !ok {
			return k, errors.New("passport: RSA-OAEP-256 needs an RSA key")
		}
		if r.N.BitLen() < MinRSABits {
			return k, fmt.Errorf("passport: RSA key of %d bits, at least %d (clause 5)", r.N.BitLen(), MinRSABits)
		}
		k.RSA = r
	case AlgA256KW:
		b, err := hex.DecodeString(strings.TrimSpace(material))
		if err != nil || len(b) != 32 {
			return k, errors.New("passport: an A256KW key is 64 hex digits (32 bytes)")
		}
		k.AES = b
	default:
		return k, fmt.Errorf("passport: algorithm %q: want %s or %s", alg, AlgRSA, AlgA256KW)
	}
	return k, nil
}

// Material returns the secret key in the form ParseDecryptionKey reads.
func (k DecryptionKey) Material() (string, error) {
	switch k.Alg {
	case AlgRSA:
		der, err := x509.MarshalPKCS8PrivateKey(k.RSA)
		if err != nil {
			return "", err
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
	case AlgA256KW:
		return strings.ToUpper(hex.EncodeToString(k.AES)), nil
	}
	return "", fmt.Errorf("passport: algorithm %q", k.Alg)
}

// PublicPEM returns the public key to give to the manufacturer, for RSA-OAEP-256 only.
func (k DecryptionKey) PublicPEM() ([]byte, error) {
	if k.Alg != AlgRSA {
		return nil, errors.New("passport: a pre-shared key has no public part")
	}
	der, err := x509.MarshalPKIXPublicKey(&k.RSA.PublicKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// Fingerprint identifies the key without showing it: SHA-256 of the DER public key for
// RSA, of the key itself for A256KW. Upper case hex.
func (k DecryptionKey) Fingerprint() string {
	var b []byte
	switch k.Alg {
	case AlgRSA:
		b, _ = x509.MarshalPKIXPublicKey(&k.RSA.PublicKey)
	case AlgA256KW:
		b = k.AES
	}
	sum := sha256.Sum256(b)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func (k DecryptionKey) joseKey() any {
	if k.Alg == AlgRSA {
		return k.RSA
	}
	return k.AES
}

var hexKey = regexp.MustCompile(`^[0-9A-F]{32}$`)

// takeKeys fills rec.Keys from the plaintext fields or by decrypting encKeys. It runs on
// records without errors only.
func takeKeys(rec *Record, keys []DecryptionKey) {
	bad := func(where, format string, args ...any) {
		rec.Findings = append(rec.Findings, Finding{Where: where, Problem: fmt.Sprintf(format, args...)})
	}
	if enc, ok := rec.Fields["encKeys"].(string); ok {
		got, findings := decrypt(enc, rec.Fields, keys)
		rec.Findings = append(rec.Findings, findings...)
		rec.Keys = got
		return
	}
	nwk, _ := rec.Fields["nwkKey"].(string)
	app, _ := rec.Fields["appKey"].(string)
	if nwk == "" {
		bad("nwkKey", "missing")
		return
	}
	rec.Keys = Keys{NwkKey: nwk, AppKey: app}
}

// decrypt opens one encKeys value (clause 5).
func decrypt(enc string, fields map[string]any, keys []DecryptionKey) (Keys, []Finding) {
	var out []Finding
	bad := func(format string, args ...any) (Keys, []Finding) {
		return Keys{}, append(out, Finding{Where: "encKeys", Problem: fmt.Sprintf(format, args...)})
	}
	jwe, err := jose.ParseEncryptedCompact(enc,
		[]jose.KeyAlgorithm{jose.RSA_OAEP_256, jose.A256KW},
		[]jose.ContentEncryption{jose.A256GCM})
	if err != nil {
		return bad("not a JWE with RSA-OAEP-256 or A256KW and A256GCM (clause 5): %v", err)
	}
	kid, alg := jwe.Header.KeyID, jwe.Header.Algorithm
	if keyID, ok := fields["keyId"].(string); ok && keyID != kid {
		return bad("keyId %q differs from the kid %q of the JWE (clause 3)", keyID, kid)
	}
	if kid == "" {
		out = append(out, Finding{Where: "encKeys", Problem: "the JWE has no kid (clause 5), every AC key of its algorithm is tried", Warning: true})
	}
	tried := 0
	for _, k := range keys {
		if k.Alg != alg || (kid != "" && k.KID != kid) {
			continue
		}
		tried++
		plain, err := jwe.Decrypt(k.joseKey())
		if err != nil {
			continue
		}
		got, findings := readKeyObject(plain)
		return got, append(out, findings...)
	}
	if tried == 0 {
		return bad("no AC key with kid %q for %s, add it as a passport key", kid, alg)
	}
	return bad("cannot be decrypted with the AC key %q (%s)", kid, alg)
}

// readKeyObject checks the decrypted key object {"nwkKey": ..., "appKey": ...}.
func readKeyObject(plain []byte) (Keys, []Finding) {
	var out []Finding
	bad := func(format string, args ...any) (Keys, []Finding) {
		return Keys{}, append(out, Finding{Where: "encKeys", Problem: fmt.Sprintf(format, args...)})
	}
	v, err := jsonschema.Decode(plain)
	if err != nil {
		return bad("decrypted content: %v", err)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return bad("decrypted content is not a JSON object")
	}
	var k Keys
	nwk, ok := obj["nwkKey"].(string)
	if !ok || !hexKey.MatchString(nwk) {
		return bad("decrypted content: nwkKey missing or not 32 upper case hex digits (clause 4.2)")
	}
	k.NwkKey = nwk
	if a, present := obj["appKey"]; present {
		app, ok := a.(string)
		if !ok || !hexKey.MatchString(app) {
			return bad("decrypted content: appKey not 32 upper case hex digits (clause 4.2)")
		}
		k.AppKey = app
	}
	for _, name := range sortedKeys(obj) {
		if name != "nwkKey" && name != "appKey" {
			out = append(out, Finding{Where: "encKeys", Problem: "decrypted content: member " + name + " ignored", Warning: true})
		}
	}
	return k, out
}
