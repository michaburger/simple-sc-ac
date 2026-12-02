package api

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

func TestManufacturers(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "ac.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	srv := httptest.NewServer((&API{Store: st}).Handler())
	defer srv.Close()

	// Generated for the test.
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pub := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))

	call := func(method, path string, body any) (int, string) {
		t.Helper()
		var rd *strings.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = strings.NewReader(string(b))
		} else {
			rd = strings.NewReader("")
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}

	if code, body := call("POST", "/api/manufacturers", ManufacturerRequest{Name: "acme", PEM: pub}); code != 201 || !strings.Contains(body, `"kind": "key"`) || !strings.Contains(body, `"fingerprint"`) {
		t.Fatalf("add: %d %s", code, body)
	}
	if code, _ := call("POST", "/api/manufacturers", ManufacturerRequest{Name: "acme", PEM: pub}); code != 409 {
		t.Fatalf("add twice: %d", code)
	}
	if code, body := call("POST", "/api/manufacturers", ManufacturerRequest{Name: "bad", PEM: "nothing"}); code != 400 || !strings.Contains(body, "PEM") {
		t.Fatalf("bad PEM: %d %s", code, body)
	}
	if code, _ := call("POST", "/api/manufacturers", map[string]string{"name": "x", "pem": pub, "extra": "1"}); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	if code, body := call("GET", "/api/manufacturers", nil); code != 200 || !strings.Contains(body, `"name": "acme"`) || strings.Contains(body, "BEGIN") {
		t.Fatalf("list: %d %s", code, body)
	}
	// The PEM file itself as the body.
	res, err := http.Post(srv.URL+"/api/manufacturers?name=acme2", "application/x-pem-file", strings.NewReader(pub))
	if err != nil || res.StatusCode != 201 {
		t.Fatalf("raw PEM: %v %v", res, err)
	}
	res.Body.Close()
	if code, _ := call("DELETE", "/api/manufacturers/acme2", nil); code != 204 {
		t.Fatalf("delete acme2: %d", code)
	}
	if code, _ := call("DELETE", "/api/manufacturers/acme", nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := call("DELETE", "/api/manufacturers/acme", nil); code != 404 {
		t.Fatalf("delete twice: %d", code)
	}
	if code, body := call("GET", "/api/manufacturers", nil); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty list: %d %s", code, body)
	}
}
