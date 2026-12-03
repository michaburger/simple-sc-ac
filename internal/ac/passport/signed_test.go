package passport

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/michaburger/simple-sc-ac/schemas"
)

// All keys and certificates here are generated for the test.

func newKey(t *testing.T, c elliptic.Curve) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(c, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func pemPublic(t *testing.T, pub any) []byte {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func pemCert(c *x509.Certificate) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
}

// cert creates a certificate for pub, signed by parent (self-signed if parent is nil).
func cert(t *testing.T, cn string, pub *ecdsa.PublicKey, parent *x509.Certificate, parentKey *ecdsa.PrivateKey, from, to time.Time, ca bool) *x509.Certificate {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             from,
		NotAfter:              to,
		IsCA:                  ca,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	if parent == nil {
		parent = tmpl
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// sign creates one JWS compact serialization with iat and optional x5c in the protected
// header. iat nil leaves it out.
func sign(t *testing.T, key any, alg jose.SignatureAlgorithm, payload []byte, iat any, chain ...*x509.Certificate) string {
	t.Helper()
	opts := &jose.SignerOptions{}
	if iat != nil {
		opts.WithHeader("iat", iat)
	}
	if len(chain) > 0 {
		x5c := make([]string, len(chain))
		for i, c := range chain {
			x5c[i] = base64.StdEncoding.EncodeToString(c.Raw)
		}
		opts.WithHeader("x5c", x5c)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	obj, err := s.Sign(payload)
	if err != nil {
		t.Fatal(err)
	}
	out, err := obj.CompactSerialize()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func file(t *testing.T, version string, records ...string) []byte {
	t.Helper()
	list := make([]any, len(records))
	for i, r := range records {
		list[i] = r
	}
	b, err := json.Marshal(map[string]any{"version": version, "passports": list})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func payload(t *testing.T, eui string) []byte {
	return doc(t, baseType(), baseEP(eui))
}

const (
	eui1 = "70-B3-D5-67-12-34-56-78"
	eui2 = "70-B3-D5-67-12-34-56-79"
)

var iat0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func trustWith(t *testing.T, name string, pemData []byte) *Trust {
	t.Helper()
	tr := &Trust{}
	if err := tr.Add(name, pemData); err != nil {
		t.Fatal(err)
	}
	return tr
}

func only(t *testing.T, d *Document) *Record {
	t.Helper()
	if !d.OK() || len(d.Records) != 1 {
		t.Fatalf("document %v, %d records", d.Findings, len(d.Records))
	}
	return d.Records[0]
}

func TestSignedFile(t *testing.T) {
	key := newKey(t, elliptic.P256())
	trust := trustWith(t, "acme", pemPublic(t, &key.PublicKey))
	f := file(t, "1.0",
		sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix()),
		sign(t, key, jose.ES256, payload(t, eui2), float64(iat0.Unix())+0.5))
	d := reader(t).ReadFile(f, trust, withKeys(Options{}))
	if len(d.Accepted()) != 2 {
		t.Fatalf("document %v, records %s / %s", d.Findings, findings(d.Records[0]), findings(d.Records[1]))
	}
	r := d.Records[1]
	if r.Passport != 1 || r.EpEUI != eui2 || r.Signer != "acme" || !r.IAT.Equal(iat0.Add(500*time.Millisecond)) || r.Fields["shAddr"] != "1A2B" {
		t.Errorf("record: %+v", r)
	}
}

func TestSignatureNotTrusted(t *testing.T) {
	key, other := newKey(t, elliptic.P256()), newKey(t, elliptic.P256())
	trust := trustWith(t, "acme", pemPublic(t, &other.PublicKey))
	r := only(t, reader(t).ReadFile(file(t, "1.0", sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix())), trust, withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "no manufacturer key matches") {
		t.Fatal(findings(r))
	}
	r = only(t, reader(t).ReadFile(file(t, "1.0", sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix())), &Trust{}, withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "no manufacturer key is configured") {
		t.Fatal(findings(r))
	}
}

func TestCertificateChain(t *testing.T) {
	caKey, leafKey, otherCAKey := newKey(t, elliptic.P256()), newKey(t, elliptic.P256()), newKey(t, elliptic.P256())
	from, to := iat0.AddDate(-1, 0, 0), iat0.AddDate(1, 0, 0)
	ca := cert(t, "Acme Root", &caKey.PublicKey, nil, caKey, from, to, true)
	leaf := cert(t, "Acme Passport Signing", &leafKey.PublicKey, ca, caKey, from, to, false)
	otherCA := cert(t, "Other Root", &otherCAKey.PublicKey, nil, otherCAKey, from, to, true)
	rec := sign(t, leafKey, jose.ES256, payload(t, eui1), iat0.Unix(), leaf)

	r := only(t, reader(t).ReadFile(file(t, "1.0", rec), trustWith(t, "acme-root", pemCert(ca)), withKeys(Options{})))
	if !r.OK() || r.Signer != "acme-root" {
		t.Fatalf("chain to the anchor: signer %q, %s", r.Signer, findings(r))
	}

	// The certificate in x5c alone is not trusted.
	unrelated := newKey(t, elliptic.P256())
	r = only(t, reader(t).ReadFile(file(t, "1.0", rec), trustWith(t, "x", pemPublic(t, &unrelated.PublicKey)), withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "no trust anchor is configured") {
		t.Fatal(findings(r))
	}
	r = only(t, reader(t).ReadFile(file(t, "1.0", rec), trustWith(t, "other", pemCert(otherCA)), withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "does not chain to a trust anchor") {
		t.Fatal(findings(r))
	}

	// A record without x5c and an anchor only.
	plain := sign(t, leafKey, jose.ES256, payload(t, eui1), iat0.Unix())
	r = only(t, reader(t).ReadFile(file(t, "1.0", plain), trustWith(t, "acme-root", pemCert(ca)), withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "no x5c certificate") {
		t.Fatal(findings(r))
	}

	// x5c with a certificate that does not belong to the signing key.
	wrong := sign(t, newKey(t, elliptic.P256()), jose.ES256, payload(t, eui1), iat0.Unix(), leaf)
	r = only(t, reader(t).ReadFile(file(t, "1.0", wrong), trustWith(t, "acme-root", pemCert(ca)), withKeys(Options{})))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "does not match the certificate") {
		t.Fatal(findings(r))
	}
}

func TestChainCheckedAtSigningTime(t *testing.T) {
	caKey, leafKey := newKey(t, elliptic.P256()), newKey(t, elliptic.P256())
	from, to := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	ca := cert(t, "Old Root", &caKey.PublicKey, nil, caKey, from, to, true)
	leaf := cert(t, "Old Signing", &leafKey.PublicKey, ca, caKey, from, to, false)
	trust := trustWith(t, "old-root", pemCert(ca))

	inside := sign(t, leafKey, jose.ES256, payload(t, eui1), time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC).Unix(), leaf)
	if r := only(t, reader(t).ReadFile(file(t, "1.0", inside), trust, withKeys(Options{}))); !r.OK() {
		t.Fatalf("signed while the certificate was valid: %s", findings(r))
	}
	after := sign(t, leafKey, jose.ES256, payload(t, eui1), time.Date(2022, 6, 1, 0, 0, 0, 0, time.UTC).Unix(), leaf)
	if r := only(t, reader(t).ReadFile(file(t, "1.0", after), trust, withKeys(Options{}))); r.OK() {
		t.Fatal("signed after the certificate expired")
	}
}

func TestOnlyES256(t *testing.T) {
	key := newKey(t, elliptic.P256())
	trust := trustWith(t, "acme", pemPublic(t, &key.PublicKey))
	p384 := newKey(t, elliptic.P384())
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	none := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","iat":1793534400}`)) + "." +
		base64.RawURLEncoding.EncodeToString(payload(t, eui1)) + "."
	for name, rec := range map[string]string{
		"HS256": sign(t, []byte("0123456789abcdef0123456789abcdef"), jose.HS256, payload(t, eui1), iat0.Unix()),
		"ES384": sign(t, p384, jose.ES384, payload(t, eui1), iat0.Unix()),
		"RS256": sign(t, rsaKey, jose.RS256, payload(t, eui1), iat0.Unix()),
		"none":  none,
	} {
		r := only(t, reader(t).ReadFile(file(t, "1.0", rec), trust, withKeys(Options{})))
		if r.OK() || !hasFinding(r.Findings, "/passports/0", "signed with ES256") {
			t.Errorf("%s: %s", name, findings(r))
		}
	}
}

func TestJSONSerializationRefused(t *testing.T) {
	key := newKey(t, elliptic.P256())
	s, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, (&jose.SignerOptions{}).WithHeader("iat", iat0.Unix()))
	obj, _ := s.Sign(payload(t, eui1))
	r := only(t, reader(t).ReadFile(file(t, "1.0", obj.FullSerialize()), trustWith(t, "acme", pemPublic(t, &key.PublicKey)), withKeys(Options{})))
	if r.OK() {
		t.Fatal("the JSON serialization is not the delivered form")
	}
}

func TestTamperedPayload(t *testing.T) {
	key := newKey(t, elliptic.P256())
	rec := sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix())
	parts := strings.Split(rec, ".")
	parts[1] = base64.RawURLEncoding.EncodeToString(payload(t, eui2))
	r := only(t, reader(t).ReadFile(file(t, "1.0", strings.Join(parts, ".")), trustWith(t, "acme", pemPublic(t, &key.PublicKey)), withKeys(Options{})))
	if r.OK() || r.EpEUI != "" {
		t.Fatalf("a changed payload is not read: %+v", r)
	}
}

func TestIAT(t *testing.T) {
	key := newKey(t, elliptic.P256())
	trust := trustWith(t, "acme", pemPublic(t, &key.PublicKey))
	last := func(eui string) (time.Time, bool) { return iat0, eui == eui1 }
	read := func(iat any, opt Options) *Record {
		return only(t, reader(t).ReadFile(file(t, "1.0", sign(t, key, jose.ES256, payload(t, eui1), iat)), trust, opt))
	}
	cases := []struct {
		name   string
		iat    any
		opt    Options
		ok     bool
		reason string
	}{
		{"missing", nil, withKeys(Options{}), false, "missing"},
		{"not a number", "2026-11-01", withKeys(Options{}), false, "NumericDate"},
		{"negative", -5, withKeys(Options{}), false, "NumericDate"},
		{"older than the last accepted", iat0.Unix() - 1, withKeys(Options{LastIAT: last}), false, "older than the record last accepted"},
		{"same as the last accepted", iat0.Unix(), withKeys(Options{LastIAT: last}), true, ""},
		{"newer", iat0.Unix() + 1, withKeys(Options{LastIAT: last}), true, ""},
		{"far in the future", iat0.Add(2 * time.Hour).Unix(), withKeys(Options{Now: func() time.Time { return iat0 }}), false, "in the future"},
		{"a little in the future", iat0.Add(30 * time.Minute).Unix(), withKeys(Options{Now: func() time.Time { return iat0 }}), true, ""},
	}
	for _, c := range cases {
		r := read(c.iat, c.opt)
		if r.OK() != c.ok || (!c.ok && !hasFinding(r.Findings, r.Findings[0].Where, c.reason)) {
			t.Errorf("%s: OK %v, %s", c.name, r.OK(), findings(r))
		}
	}
	// The rule is per end-point: another end-point with an old iat is not affected.
	other := only(t, reader(t).ReadFile(file(t, "1.0", sign(t, key, jose.ES256, payload(t, eui2), iat0.Unix()-100)), trust, withKeys(Options{LastIAT: last})))
	if !other.OK() {
		t.Error(findings(other))
	}
}

func TestPayloadProblems(t *testing.T) {
	key := newKey(t, elliptic.P256())
	trust := trustWith(t, "acme", pemPublic(t, &key.PublicKey))
	read := func(p []byte) *Record {
		return only(t, reader(t).ReadFile(file(t, "1.0", sign(t, key, jose.ES256, p, iat0.Unix())), trust, withKeys(Options{})))
	}

	r := read(doc(t, baseType(), baseEP(eui1), baseEP(eui2)))
	if r.OK() || !hasFinding(r.Findings, "/passports/0", "exactly one") {
		t.Errorf("two end-points: %s", findings(r))
	}
	bad := baseEP("70-b3-d5-67-12-34-56-78")
	r = read(doc(t, baseType(), bad))
	if r.OK() || !hasFinding(r.Findings, "/passports/0/payload/epTypes/0/epInfo/0/epEui", "does not match") {
		t.Errorf("invalid payload: %s", findings(r))
	}
	ep := baseEP(eui1)
	delete(ep, "encKeys")
	r = read(doc(t, baseType(), ep))
	if r.OK() || !hasFinding(r.Findings, "", "no key material") || r.EpEUI != eui1 {
		t.Errorf("merged record rules apply: %s", findings(r))
	}
	r = read([]byte("not json"))
	if r.OK() || !hasFinding(r.Findings, "/passports/0/payload", "json") {
		t.Errorf("payload not JSON: %s", findings(r))
	}
}

func TestDuplicateAcrossRecords(t *testing.T) {
	key := newKey(t, elliptic.P256())
	f := file(t, "1.0",
		sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix()),
		sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix()+10))
	d := reader(t).ReadFile(f, trustWith(t, "acme", pemPublic(t, &key.PublicKey)), withKeys(Options{}))
	if len(d.Accepted()) != 0 || !hasFinding(d.Records[0].Findings, "epEui", "appears 2 times") {
		t.Fatalf("%s / %s", findings(d.Records[0]), findings(d.Records[1]))
	}
}

func TestCleartextFile(t *testing.T) {
	clear := payload(t, eui1)
	d := reader(t).ReadFile(clear, &Trust{}, withKeys(Options{}))
	if d.OK() || !hasFinding(d.Findings, "", "allow_unsigned in [passport] is off") {
		t.Fatalf("unsigned refused by default: %v", d.Findings)
	}
	d = reader(t).ReadFile(clear, &Trust{}, withKeys(Options{AllowUnsigned: true}))
	if len(d.Accepted()) != 1 || d.Records[0].Passport != -1 || d.Records[0].Signer != "" {
		t.Fatalf("unsigned allowed: %v %+v", d.Findings, d.Records)
	}
}

func TestFileErrors(t *testing.T) {
	cases := map[string]string{
		`{"version": "1.0"}`:                                  "missing, required",
		`{"version": "1.0", "passports": {}}`:                 "want an array",
		`{"version": "1.0", "passports": []}`:                 "no records",
		`{"version": "9.9", "passports": ["a.b.c"]}`:          "not supported",
		`{"passports": ["a.b.c"]}`:                            "missing or not a string",
		`{"version": "1.0", "passports": [], "x": 1, "x": 2}`: "appears twice",
	}
	for in, want := range cases {
		d := reader(t).ReadFile([]byte(in), &Trust{}, withKeys(Options{}))
		if d.OK() || !hasFinding(d.Findings, d.Findings[0].Where, want) {
			t.Errorf("%s: want ...%s..., got %v", in, want, d.Findings)
		}
	}
	d := reader(t).ReadFile([]byte(`{"version": "1.0", "passports": [5], "note": "x"}`), &Trust{}, withKeys(Options{}))
	if !d.OK() || d.Records[0].OK() || !hasFinding(d.Findings, "/note", "ignored") {
		t.Errorf("element not a string: %v / %s", d.Findings, findings(d.Records[0]))
	}
}

func TestPayloadVersionDiffers(t *testing.T) {
	data, _ := schemas.FS.ReadFile("passport-1.0.schema.json")
	r, err := NewReader(schemas.FS, fstest.MapFS{"passport-1.1.schema.json": {Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	key := newKey(t, elliptic.P256())
	rec := only(t, r.ReadFile(file(t, "1.1", sign(t, key, jose.ES256, payload(t, eui1), iat0.Unix())), trustWith(t, "acme", pemPublic(t, &key.PublicKey)), withKeys(Options{})))
	if !rec.OK() || !hasFinding(rec.Findings, "/passports/0/payload/version", "the file says") {
		t.Fatal(findings(rec))
	}
}

func TestParseTrustEntry(t *testing.T) {
	p256 := newKey(t, elliptic.P256())
	e, err := ParseTrustEntry("acme", pemPublic(t, &p256.PublicKey))
	if err != nil || e.Kind != KindKey || len(e.Fingerprint) != 64 {
		t.Fatalf("P-256 key: %+v %v", e, err)
	}
	ca := cert(t, "Root", &p256.PublicKey, nil, p256, iat0, iat0.AddDate(1, 0, 0), true)
	if e, err := ParseTrustEntry("root", pemCert(ca)); err != nil || e.Kind != KindAnchor || e.Cert == nil {
		t.Fatalf("certificate: %+v %v", e, err)
	}
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	for name, in := range map[string][]byte{
		"P-384":      pemPublic(t, &newKey(t, elliptic.P384()).PublicKey),
		"RSA":        pemPublic(t, &rsaKey.PublicKey),
		"no PEM":     []byte("hello"),
		"two blocks": append(pemCert(ca), pemCert(ca)...),
		"other type": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte{1}}),
	} {
		if _, err := ParseTrustEntry("x", in); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := ParseTrustEntry(" ", pemPublic(t, &p256.PublicKey)); err == nil {
		t.Error("empty name: want an error")
	}
}
