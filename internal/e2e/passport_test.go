package e2e

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	acapi "github.com/michaburger/simple-sc-ac/internal/ac/api"
	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
	"github.com/michaburger/simple-sc-ac/schemas"
)

// The blueprint carried in the passport. The fake engine reads the first byte of every
// uplink as "first" and multiplies it with calibration.scale.
const passportBP = `{"version":"1.0","typeEui":"020000000000bb01","meta":{"name":"Test sensor","vendor":"Test"},"calibration":{"scale":2}}`

func fakeEngine(t *testing.T) *blueprint.Engine {
	t.Helper()
	src, err := os.ReadFile("../ac/blueprint/testdata/fake-engine.js")
	if err != nil {
		t.Fatal(err)
	}
	e, err := blueprint.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// startPassportAC starts an AC that reads passports and decodes with the fake blueprint
// engine, and its REST interface.
func startPassportAC(t *testing.T, s *sc, eui idt.EUI64) (*ac, string) {
	t.Helper()
	rd, err := passport.NewReader(schemas.FS)
	if err != nil {
		t.Fatal(err)
	}
	a := startACWith(t, s, enrollAC(t, s, eui, "lab"), eui, node.Config{Passports: rd, Blueprints: fakeEngine(t)})
	srv := httptest.NewServer((&acapi.API{Node: a.node, Store: a.store, ACEui: eui}).Handler())
	t.Cleanup(srv.Close)
	return a, srv.URL + "/api/"
}

func call(t *testing.T, method, url, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, b
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

// passportRecord is one signed record: an end-point of class a with the blueprint, its
// keys encrypted for the AC key ek.
func passportRecord(t *testing.T, signer *ecdsa.PrivateKey, ek passport.EncryptionKey, eui idt.EUI64, sh, nwkKey string) string {
	t.Helper()
	enc, err := passport.EncryptKeys(ek, nwkKey, randomHex(t, 16))
	if err != nil {
		t.Fatal(err)
	}
	var bp any
	_ = json.Unmarshal([]byte(passportBP), &bp)
	payload, _ := json.Marshal(map[string]any{"version": "1.0", "epTypes": []any{map[string]any{
		"epClass": "a", "profile": "eu1", "protocolDescriptor": "mioty.blueprint", "blueprint": bp,
		"epInfo": []any{map[string]any{"epEui": eui.String(), "shAddr": sh, "encKeys": enc}},
	}}})
	jws, err := passport.Sign(payload, signer, time.Now().Add(-time.Minute).Truncate(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return jws
}

func importFile(t *testing.T, base, name string, records ...string) node.ImportReport {
	t.Helper()
	file, err := passport.File("1.0", records)
	if err != nil {
		t.Fatal(err)
	}
	code, body := call(t, "POST", base+"passports?name="+name, string(file))
	var rep node.ImportReport
	if err := json.Unmarshal(body, &rep); code != 200 || err != nil {
		t.Fatalf("import %s: %d %s", name, code, body)
	}
	return rep
}

// E2E-3 without ACINT: a manufacturer's signed and encrypted passport, imported over
// the AC REST interface, registers the end-points at the SC. They attach over the air
// through a simulated base station, and their uplinks are stored decoded by the
// blueprint of the passport. Both key-encryption algorithms, BSSCI 1.1 and 1.0.
func TestPassportToDecodedUplink(t *testing.T) {
	for i, ver := range []string{"1.1.0", "1.0.0"} {
		t.Run(ver, func(t *testing.T) {
			s := startSC(t)
			acEUI := idt.EUI64(0x02000000000000F1 + uint64(i))
			a, base := startPassportAC(t, s, acEUI)
			waitFor(t, "AC connected", func() bool { return a.client(t).Info().Connected })

			// The manufacturer's signing key, generated here, made known to the AC.
			mk, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			der, _ := x509.MarshalPKIXPublicKey(&mk.PublicKey)
			pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
			if code, body := call(t, "POST", base+"manufacturers?name=testmaker", pubPEM); code != 201 {
				t.Fatalf("manufacturer: %d %s", code, body)
			}
			if code, body := call(t, "GET", base+"manufacturers", ""); code != 200 || !bytes.Contains(body, []byte(`"testmaker"`)) {
				t.Fatalf("manufacturers: %d %s", code, body)
			}

			// The AC keys for encKeys: an RSA key pair made by the AC, whose public key
			// goes to the manufacturer, and a pre-shared A256KW key.
			if code, body := call(t, "POST", base+"passportkeys", `{"kid":"ac-rsa"}`); code != 201 {
				t.Fatalf("RSA key: %d %s", code, body)
			}
			code, rsaPub := call(t, "GET", base+"passportkeys/ac-rsa/public", "")
			if code != 200 {
				t.Fatalf("public key: %d %s", code, rsaPub)
			}
			ekRSA, err := passport.ParseEncryptionKey("ac-rsa", passport.AlgRSA, string(rsaPub))
			if err != nil {
				t.Fatal(err)
			}
			psk := randomHex(t, 32)
			if code, body := call(t, "POST", base+"passportkeys", `{"kid":"ac-psk","alg":"A256KW","key":"`+psk+`"}`); code != 201 {
				t.Fatalf("A256KW key: %d %s", code, body)
			}
			ekPSK, err := passport.ParseEncryptionKey("ac-psk", passport.AlgA256KW, psk)
			if err != nil {
				t.Fatal(err)
			}

			type device struct {
				alg    string
				eui    idt.EUI64
				sh     string
				nwkKey string
			}
			devs := []device{
				{passport.AlgRSA, 0x0200000000002001, "2001", randomHex(t, 16)},
				{passport.AlgA256KW, 0x0200000000002002, "2002", randomHex(t, 16)},
			}

			// Negative first: a record with a broken signature is refused, and nothing
			// reaches the SC.
			bad := passportRecord(t, mk, ekRSA, 0x0200000000002009, "2009", randomHex(t, 16))
			dot := strings.LastIndex(bad, ".") + 1
			c := byte('A')
			if bad[dot] == 'A' {
				c = 'B'
			}
			bad = bad[:dot] + string(c) + bad[dot+1:]
			rep := importFile(t, base, "tampered.json", bad)
			if rep.Accepted != 0 || rep.Rejected != 1 || !strings.Contains(strings.Join(rep.EndPoints[0].Problems, ";"), "signature not verified") {
				t.Fatalf("tampered passport: %+v", rep)
			}
			if _, err := s.reg.EndPoint("02-00-00-00-00-00-20-09"); !errors.Is(err, registry.ErrNotFound) {
				t.Fatalf("refused end-point at the SC: %v", err)
			}
			if _, err := a.store.EndPoint("02-00-00-00-00-00-20-09"); err == nil {
				t.Fatal("refused end-point stored at the AC")
			}
			if eps, _ := s.reg.EndPoints(false); len(eps) != 0 {
				t.Fatalf("SC has %d end-points after the refused import", len(eps))
			}

			rep = importFile(t, base, "delivery.json",
				passportRecord(t, mk, ekRSA, devs[0].eui, devs[0].sh, devs[0].nwkKey),
				passportRecord(t, mk, ekPSK, devs[1].eui, devs[1].sh, devs[1].nwkKey))
			if rep.Accepted != 2 || rep.Rejected != 0 {
				t.Fatalf("import: %+v", rep)
			}
			b := dialBSWith(t, s, 0x02000000000000B1, ver, 0)
			if b.Session != ver {
				t.Fatalf("session version %s", b.Session)
			}
			for j, d := range devs {
				eui := d.eui.String()
				r := rep.EndPoints[j]
				if r.EpEUI != eui || r.Signer != "testmaker" || len(r.Registrations) != 1 || r.Registrations[0].State != "registered" {
					t.Fatalf("%s: report %+v", d.alg, r)
				}
				e, err := a.store.EndPoint(eui)
				if err != nil || e.Source != "passport" || e.NwkKey != d.nwkKey || e.Blueprint != "020000000000BB01" {
					t.Fatalf("%s: AC end-point %+v %v", d.alg, e, err)
				}
				// The SC has the end-point with the network key of the passport, owned by
				// this AC.
				se, err := s.reg.EndPoint(eui)
				if err != nil || se.OwnerAC != acEUI.String() || !strings.EqualFold(se.NwkKey, d.nwkKey) || se.Class != "a" || se.State != "registered" {
					t.Fatalf("%s: SC end-point %+v %v", d.alg, se, err)
				}

				key, _ := idt.ParseKey(d.nwkKey)
				ep := &bs.EndPoint{EUI: d.eui, NwkKey: key[:]}
				res, err := b.Attach(context.Background(), ep, 9, -80)
				if err != nil || !bytes.Equal(res.NwkSnKey, res.Expected) {
					t.Fatalf("%s: attach %+v %v", d.alg, res, err)
				}
				waitFor(t, "attached at the AC", func() bool { st, err := a.store.StateOf(eui); return err == nil && st.Status == "attached" })
				ep.PacketCnt++
				if err := b.Uplink(context.Background(), ep, ep.PacketCnt, []byte{0x15, 0x00}, 9, -80); err != nil {
					t.Fatal(err)
				}
				// The values are stored right after the uplink.
				waitFor(t, "decoded uplink at the AC", func() bool {
					u, _ := a.store.Uplinks(eui, 1)
					return len(u) == 1 && (len(u[0].Values) > 0 || u[0].DecodeError != "")
				})
				u, _ := a.store.Uplinks(eui, 1)
				if u[0].Payload != "1500" || string(u[0].Values) != `{"first":42}` || u[0].DecodeError != "" {
					t.Fatalf("%s: uplink %+v", d.alg, u[0])
				}
				// The same through the REST interface.
				code, body := call(t, "GET", base+"uplinks?ep="+eui, "")
				var ups []struct {
					Values map[string]float64 `json:"values"`
				}
				if err := json.Unmarshal(body, &ups); code != 200 || err != nil || len(ups) != 1 || ups[0].Values["first"] != 42 {
					t.Fatalf("%s: REST uplinks %d %s", d.alg, code, body)
				}
			}
			if code, body := call(t, "GET", base+"blueprints/020000000000BB01", ""); code != 200 || !bytes.Contains(body, []byte("Test sensor")) {
				t.Fatalf("blueprint from the passport: %d %s", code, body)
			}
		})
	}
}
