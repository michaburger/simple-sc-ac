package passport

import (
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

var (
	rsaOnce sync.Once
	rsaKEK  DecryptionKey
)

// testRSA generates one RSA key-encryption key for all tests, it takes a moment.
func testRSA(t *testing.T) DecryptionKey {
	t.Helper()
	rsaOnce.Do(func() {
		k, err := NewRSAKey("rsa-1")
		if err != nil {
			t.Fatal(err)
		}
		rsaKEK = k
	})
	return rsaKEK
}

func encWith(t *testing.T, alg jose.KeyAlgorithm, enc jose.ContentEncryption, key any, kid, content string) string {
	t.Helper()
	e, err := jose.NewEncrypter(enc, jose.Recipient{Algorithm: alg, Key: key, KeyID: kid}, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := e.Encrypt([]byte(content))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := obj.CompactSerialize()
	return s
}

func TestDecryptBothAlgorithms(t *testing.T) {
	rsaK := testRSA(t)
	content := `{"nwkKey":"0123456789ABCDEF0123456789ABCDEF","appKey":"FEDCBA9876543210FEDCBA9876543210"}`
	for _, c := range []struct {
		name string
		k    DecryptionKey
	}{{"RSA-OAEP-256", rsaK}, {"A256KW", testKEK}} {
		ep := baseEP(eui1)
		ep["encKeys"] = encryptKeys(c.k, content)
		ep["keyId"] = c.k.KID
		d := reader(t).Read(doc(t, baseType(), ep), Options{Keys: []DecryptionKey{testKEK, rsaK}})
		r := d.Records[0]
		if !r.OK() || r.Keys.NwkKey != "0123456789ABCDEF0123456789ABCDEF" || r.Keys.AppKey != "FEDCBA9876543210FEDCBA9876543210" {
			t.Errorf("%s: %s, keys set: %v", c.name, findings(r), r.Keys.NwkKey != "")
		}
	}
}

func TestPlaintextKeysTaken(t *testing.T) {
	ep := baseEP(eui1)
	delete(ep, "encKeys")
	ep["nwkKey"] = "0123456789ABCDEF0123456789ABCDEF"
	r := reader(t).Read(doc(t, baseType(), ep), Options{AllowPlaintextKeys: true}).Records[0]
	if !r.OK() || r.Keys.NwkKey != "0123456789ABCDEF0123456789ABCDEF" || r.Keys.AppKey != "" {
		t.Fatal(findings(r))
	}
}

func TestDecryptFailures(t *testing.T) {
	rsaK := testRSA(t)
	good := `{"nwkKey":"0123456789ABCDEF0123456789ABCDEF"}`
	otherKEK := DecryptionKey{KID: "1", Alg: AlgA256KW, AES: randomBytes(32)}
	cases := []struct {
		name, encKeys, keyID, reason string
	}{
		{"unknown kid", encryptKeys(DecryptionKey{KID: "9", Alg: AlgA256KW, AES: randomBytes(32)}, good), "", `no AC key with kid "9"`},
		{"same kid, other key", encryptKeys(otherKEK, good), "", "cannot be decrypted"},
		{"keyId differs from kid", encryptKeys(testKEK, good), "7", "differs from the kid"},
		{"plain RSA-OAEP (SHA-1)", encWith(t, jose.RSA_OAEP, jose.A256GCM, &rsaK.RSA.PublicKey, rsaK.KID, good), "", "not a JWE with RSA-OAEP-256 or A256KW"},
		{"A128KW", encWith(t, jose.A128KW, jose.A256GCM, randomBytes(16), "1", good), "", "not a JWE"},
		{"A128GCM content", encWith(t, jose.A256KW, jose.A128GCM, testKEK.AES, "1", good), "", "not a JWE"},
		{"lower case key inside", encryptKeys(testKEK, `{"nwkKey":"0123456789abcdef0123456789abcdef"}`), "", "nwkKey missing or not"},
		{"no nwkKey inside", encryptKeys(testKEK, `{"appKey":"0123456789ABCDEF0123456789ABCDEF"}`), "", "nwkKey missing"},
		{"not an object inside", encryptKeys(testKEK, `["x"]`), "", "not a JSON object"},
		{"duplicate member inside", encryptKeys(testKEK, `{"nwkKey":"0123456789ABCDEF0123456789ABCDEF","nwkKey":"00000000000000000000000000000001"}`), "", "appears twice"},
	}
	for _, c := range cases {
		ep := baseEP(eui1)
		ep["encKeys"] = c.encKeys
		if c.keyID != "" {
			ep["keyId"] = c.keyID
		}
		r := reader(t).Read(doc(t, baseType(), ep), Options{Keys: []DecryptionKey{testKEK, rsaK}}).Records[0]
		if r.OK() || !hasFinding(r.Findings, "encKeys", c.reason) || r.Keys.NwkKey != "" {
			t.Errorf("%s: want ...%s..., got %s", c.name, c.reason, findings(r))
		}
	}
}

func TestDecryptWithoutKid(t *testing.T) {
	ep := baseEP(eui1)
	ep["encKeys"] = encWith(t, jose.A256KW, jose.A256GCM, testKEK.AES, "", `{"nwkKey":"0123456789ABCDEF0123456789ABCDEF","extra":1}`)
	r := reader(t).Read(doc(t, baseType(), ep), withKeys(Options{})).Records[0]
	if !r.OK() || r.Keys.NwkKey == "" || !hasFinding(r.Findings, "encKeys", "no kid") || !hasFinding(r.Findings, "encKeys", "extra ignored") {
		t.Fatal(findings(r))
	}
}

func TestDecryptionKeyMaterial(t *testing.T) {
	rsaK := testRSA(t)
	m, err := rsaK.Material()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseDecryptionKey("rsa-1", AlgRSA, m)
	if err != nil || back.Fingerprint() != rsaK.Fingerprint() {
		t.Fatalf("RSA round trip: %v", err)
	}
	pub, err := rsaK.PublicPEM()
	if err != nil || !strings.Contains(string(pub), "PUBLIC KEY") {
		t.Fatalf("public key: %v", err)
	}
	m, _ = testKEK.Material()
	if back, err := ParseDecryptionKey("1", AlgA256KW, m); err != nil || string(back.AES) != string(testKEK.AES) {
		t.Fatalf("A256KW round trip: %v", err)
	}
	if _, err := testKEK.PublicPEM(); err == nil {
		t.Error("a pre-shared key has no public part")
	}

	small, _ := rsa.GenerateKey(rand.Reader, 2048)
	der, _ := x509.MarshalPKCS8PrivateKey(small)
	for name, c := range map[string][3]string{
		"RSA below 3072":   {"k", AlgRSA, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))},
		"RSA not PEM":      {"k", AlgRSA, "nothing"},
		"A256KW too short": {"k", AlgA256KW, "0011"},
		"A256KW not hex":   {"k", AlgA256KW, strings.Repeat("Z", 64)},
		"unknown alg":      {"k", "A128KW", strings.Repeat("0", 32)},
		"no kid":           {" ", AlgA256KW, strings.Repeat("0", 64)},
	} {
		if _, err := ParseDecryptionKey(c[0], c[1], c[2]); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestMakeHelpers(t *testing.T) {
	rsaK := testRSA(t)
	pub, _ := rsaK.PublicPEM()
	ek, err := ParseEncryptionKey(rsaK.KID, AlgRSA, string(pub))
	if err != nil {
		t.Fatal(err)
	}
	enc, err := EncryptKeys(ek, "0123456789ABCDEF0123456789ABCDEF", "")
	if err != nil {
		t.Fatal(err)
	}
	ep := baseEP(eui1)
	ep["encKeys"] = enc
	r := reader(t).Read(doc(t, baseType(), ep), Options{Keys: []DecryptionKey{rsaK}}).Records[0]
	if !r.OK() || r.Keys.NwkKey != "0123456789ABCDEF0123456789ABCDEF" {
		t.Fatal(findings(r))
	}
	m, _ := testKEK.Material()
	if _, err := ParseEncryptionKey("1", AlgA256KW, m); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseEncryptionKey("1", AlgRSA, m); err == nil {
		t.Fatal("hex is not an RSA key")
	}

	key := newKey(t, elliptic.P256())
	jws, err := Sign(doc(t, baseType(), baseEP(eui1)), key, iat0)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := File("1.0", []string{jws})
	d := reader(t).ReadFile(f, trustWith(t, "acme", pemPublic(t, &key.PublicKey)), withKeys(Options{Now: func() time.Time { return iat0 }}))
	if len(d.Accepted()) != 1 || d.Accepted()[0].Keys.NwkKey == "" {
		t.Fatalf("%v %v", d.Findings, d.Records)
	}
	if _, err := Sign(nil, newKey(t, elliptic.P384()), iat0); err == nil {
		t.Fatal("P-384 is not ES256")
	}
}
