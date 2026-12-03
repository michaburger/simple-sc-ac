package api

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/schemas"
)

func newACWithPassports(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	srv, st, _ := newAC(t, node.Config{})
	return srv, st
}

// newAC starts an API on a node with passports. cfg gives the blueprint engine and the
// passport options, the rest is filled in.
func newAC(t *testing.T, cfg node.Config) (*httptest.Server, *store.Store, *node.Node) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	rd, err := passport.NewReader(schemas.FS)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DataDir, cfg.Store, cfg.Log, cfg.Passports = dir, st, slog.New(slog.NewTextHandler(io.Discard, nil)), rd
	n, err := node.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer((&API{Node: n, Store: st}).Handler())
	t.Cleanup(srv.Close)
	return srv, st, n
}

func do(t *testing.T, method, url, contentType, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// signedRecord builds one signed record for an end-point of class a.
func signedRecord(t *testing.T, key *ecdsa.PrivateKey, ek passport.EncryptionKey, eui string, iat time.Time) string {
	t.Helper()
	enc, err := passport.EncryptKeys(ek, "0123456789ABCDEF0123456789ABCDEF", "FEDCBA9876543210FEDCBA9876543210")
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(map[string]any{"version": "1.0", "epTypes": []any{map[string]any{
		"epClass": "a", "profile": "eu868", "protocolDescriptor": "acme.sensor",
		"epInfo": []any{map[string]any{"epEui": eui, "shAddr": "1A2B", "encKeys": enc, "packetCnt": 7}},
	}}})
	jws, err := passport.Sign(payload, key, iat)
	if err != nil {
		t.Fatal(err)
	}
	return jws
}

func TestPassportImport(t *testing.T) {
	srv, st := newACWithPassports(t)
	base := srv.URL + "/api/"

	// The AC key pair for encKeys, and its public key for the manufacturer.
	code, body := do(t, "POST", base+"passportkeys", "application/json", `{"kid":"ac-1"}`)
	if code != 201 || !strings.Contains(body, "PUBLIC KEY") || strings.Contains(body, "PRIVATE") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do(t, "POST", base+"passportkeys", "application/json", `{"kid":"ac-1"}`); code != 409 {
		t.Fatalf("same kid again: %d", code)
	}
	if code, body := do(t, "POST", base+"passportkeys", "application/json", `{"kid":"psk","alg":"A256KW"}`); code != 400 {
		t.Fatalf("A256KW without key: %d %s", code, body)
	}
	code, pubPEM := do(t, "GET", base+"passportkeys/ac-1/public", "", "")
	if code != 200 || !strings.HasPrefix(pubPEM, "-----BEGIN PUBLIC KEY") {
		t.Fatalf("%d %s", code, pubPEM)
	}
	ek, err := passport.ParseEncryptionKey("ac-1", passport.AlgRSA, pubPEM)
	if err != nil {
		t.Fatal(err)
	}

	// The manufacturer's signing key, trusted by the AC. Generated for the test.
	mk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&mk.PublicKey)
	if code, body := do(t, "POST", base+"manufacturers?name=acme", "", string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))); code != 201 {
		t.Fatalf("%d %s", code, body)
	}

	iat := time.Now().Add(-time.Minute).Truncate(time.Second)
	other := ek
	other.KID = "unknown"
	file, _ := passport.File("1.0", []string{
		signedRecord(t, mk, ek, "70-B3-D5-67-70-00-00-01", iat),
		signedRecord(t, mk, other, "70-B3-D5-67-70-00-00-02", iat),
	})
	code, body = do(t, "POST", base+"passports?name=batch1.json", "application/json", string(file))
	var rep node.ImportReport
	_ = json.Unmarshal([]byte(body), &rep)
	if code != 200 || rep.Accepted != 1 || rep.Rejected != 1 || rep.EndPoints[0].Signer != "acme" ||
		!strings.Contains(strings.Join(rep.EndPoints[1].Problems, ";"), `no AC key with kid "unknown"`) {
		t.Fatalf("%d %s", code, body)
	}

	ep, err := st.EndPoint("70-B3-D5-67-70-00-00-01")
	if err != nil || ep.Source != "passport" || ep.NwkKey != "0123456789ABCDEF0123456789ABCDEF" || ep.AppKey == "" ||
		ep.PacketCnt != 7 || ep.ShAddr == nil || *ep.ShAddr != 0x1A2B || ep.Profile != "eu868" {
		t.Fatalf("%+v %v", ep, err)
	}
	code, body = do(t, "GET", base+"endpoints/70-B3-D5-67-70-00-00-01", "", "")
	if code != 200 || !strings.Contains(body, `"protocolDescriptor": "acme.sensor"`) || strings.Contains(body, "encKeys") ||
		strings.Contains(body, "0123456789ABCDEF0123456789ABCDEF") {
		t.Fatalf("%d %s", code, body)
	}

	// The same record again is accepted, an older one is refused (iat rule).
	if _, body := do(t, "POST", base+"passports", "", string(file)); !strings.Contains(body, `"accepted": 1`) {
		t.Fatal(body)
	}
	old, _ := passport.File("1.0", []string{signedRecord(t, mk, ek, "70-B3-D5-67-70-00-00-01", iat.Add(-time.Hour))})
	if _, body := do(t, "POST", base+"passports", "", string(old)); !strings.Contains(body, `"accepted": 0`) || !strings.Contains(body, "iat") {
		t.Fatal(body)
	}

	// A cleartext document is refused unless allowed.
	if _, body := do(t, "POST", base+"passports", "", `{"version":"1.0","epTypes":[]}`); !strings.Contains(body, "allow_unsigned") {
		t.Fatal(body)
	}

	code, body = do(t, "GET", base+"passports", "", "")
	if code != 200 || strings.Count(body, `"id"`) != 4 {
		t.Fatalf("%d %s", code, body)
	}
	code, body = do(t, "GET", base+"passports/1", "", "")
	if code != 200 || !strings.Contains(body, "batch1.json") || !strings.Contains(body, "70-B3-D5-67-70-00-00-02") {
		t.Fatalf("%d %s", code, body)
	}
	if code, _ := do(t, "DELETE", base+"passportkeys/ac-1", "", ""); code != 204 {
		t.Fatal(code)
	}
	if code, _ := do(t, "GET", base+"passportkeys/ac-1/public", "", ""); code != 404 {
		t.Fatal(code)
	}
}
