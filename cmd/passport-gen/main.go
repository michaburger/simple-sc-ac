// Command passport-gen makes End-Point Passport files for tests: signed and encrypted
// like a manufacturer delivers them, with fresh random keys, and optionally with records
// that simple-ac has to reject. It also writes the end-points as EUI:KEY lines for
// sim-bs -ep-file.
//
//	passport-gen -enc-key ac-1.pem -kid ac-1 -n 3 -invalid
//
// Never use the keys of real devices with it.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

const version = "1.0"

type options struct {
	n                  int
	firstEUI           idt.EUI64
	class, profile, pd string
	signingKey         string
	encKey, kid, psk   string
	plain, unsigned    bool
	invalid            bool
	out, keysOut       string
	iat                time.Time
	signer             *ecdsa.PrivateKey
	enc                passport.EncryptionKey
	lines              []string // EUI:KEY of the valid end-points
	expect             []string // what simple-ac says about each record
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "passport-gen:", err)
		os.Exit(1)
	}
}

func run() error {
	o := options{}
	eui := flag.String("eui", "02-00-00-00-00-00-10-01", "EUI-64 of the first end-point, the others count up")
	flag.IntVar(&o.n, "n", 3, "number of valid end-points")
	flag.StringVar(&o.class, "class", "a", "end-point class: z, a, b or c")
	flag.StringVar(&o.profile, "profile", "eu1", "profile of the end-points")
	flag.StringVar(&o.pd, "descriptor", "test.sensor", "protocol descriptor of the end-points")
	flag.StringVar(&o.signingKey, "signing-key", "manufacturer.key", "manufacturer signing key (PEM, ECDSA P-256), created if missing")
	flag.StringVar(&o.encKey, "enc-key", "", "public key of the Application Center for encKeys (PEM), from GET /api/passportkeys/{kid}/public")
	flag.StringVar(&o.psk, "psk", "", "pre-shared A256KW key for encKeys, 64 hex digits, instead of -enc-key")
	flag.StringVar(&o.kid, "kid", "", "kid of the Application Center key")
	flag.BoolVar(&o.plain, "plain", false, "keys unencrypted as nwkKey and appKey, needs allow_plaintext_keys in simple-ac")
	flag.BoolVar(&o.unsigned, "unsigned", false, "write a cleartext document without signatures, needs allow_unsigned in simple-ac")
	flag.BoolVar(&o.invalid, "invalid", false, "add records that simple-ac has to reject, one flaw each")
	flag.StringVar(&o.out, "out", "passports.json", "passport file to write")
	flag.StringVar(&o.keysOut, "keys", "endpoints.txt", "EUI:KEY lines of the valid end-points, for sim-bs -ep-file")
	iat := flag.String("iat", "", "signing time, RFC 3339, default now")
	flag.Parse()

	var err error
	if o.firstEUI, err = idt.ParseEUI64(*eui); err != nil {
		return err
	}
	if _, err := idt.ParseClass(o.class); err != nil {
		return err
	}
	o.iat = time.Now().Truncate(time.Second)
	if *iat != "" {
		if o.iat, err = time.Parse(time.RFC3339, *iat); err != nil {
			return fmt.Errorf("-iat: %w", err)
		}
	}
	switch {
	case o.plain:
	case o.encKey != "" && o.psk != "":
		return errors.New("-enc-key or -psk, not both")
	case o.encKey != "":
		pemData, err := os.ReadFile(o.encKey)
		if err != nil {
			return err
		}
		if o.enc, err = passport.ParseEncryptionKey(o.kid, passport.AlgRSA, string(pemData)); err != nil {
			return fmt.Errorf("-enc-key: %w", err)
		}
	case o.psk != "":
		if o.enc, err = passport.ParseEncryptionKey(o.kid, passport.AlgA256KW, o.psk); err != nil {
			return fmt.Errorf("-psk: %w", err)
		}
	default:
		return errors.New("give -enc-key and -kid, -psk and -kid, or -plain")
	}
	if !o.unsigned {
		if o.signer, err = signingKey(o.signingKey); err != nil {
			return err
		}
	}

	file, err := o.build()
	if err != nil {
		return err
	}
	if err := os.WriteFile(o.out, file, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(o.keysOut, []byte(strings.Join(o.lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	fmt.Printf("%s: %d records, %s: %d end-points for sim-bs -ep-file\n", o.out, len(o.expect), o.keysOut, len(o.lines))
	for i, e := range o.expect {
		fmt.Printf("  %2d  %s\n", i, e)
	}
	return nil
}

// signingKey reads the manufacturer key, or creates it with its public key next to it.
func signingKey(file string) (*ecdsa.PrivateKey, error) {
	if data, err := os.ReadFile(file); err == nil {
		b, _ := pem.Decode(data)
		if b == nil {
			return nil, fmt.Errorf("%s: not PEM", file)
		}
		k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
		if err != nil {
			if k, err = x509.ParseECPrivateKey(b.Bytes); err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
		}
		ec, ok := k.(*ecdsa.PrivateKey)
		if !ok || ec.Curve != elliptic.P256() {
			return nil, fmt.Errorf("%s: want an ECDSA P-256 key", file)
		}
		return ec, nil
	}
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	pub, _ := x509.MarshalPKIXPublicKey(&k.PublicKey)
	pubFile := strings.TrimSuffix(file, ".key") + ".pub.pem"
	if err := os.WriteFile(pubFile, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}), 0o644); err != nil {
		return nil, err
	}
	fmt.Printf("new signing key %s, give %s to simple-ac:\n  curl --data-binary @%s \"localhost:8108/api/manufacturers?name=test\"\n", file, pubFile, pubFile)
	return k, nil
}

func randomKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

// endPoint returns the fields of one end-point with fresh keys.
func (o *options) endPoint(eui idt.EUI64, i int) (map[string]any, string, error) {
	nwk, app := randomKey(), randomKey()
	ep := map[string]any{"epEui": eui.String(), "shAddr": fmt.Sprintf("%04X", 0x1000+i)}
	if o.plain {
		ep["nwkKey"], ep["appKey"] = nwk, app
		return ep, nwk, nil
	}
	enc, err := passport.EncryptKeys(o.enc, nwk, app)
	if err != nil {
		return nil, "", err
	}
	ep["encKeys"] = enc
	return ep, nwk, nil
}

func (o *options) typeFields() map[string]any {
	t := map[string]any{"epClass": o.class, "profile": o.profile, "protocolDescriptor": o.pd}
	switch o.class {
	case "b":
		t["syncUphold"] = 1
	case "c":
		t["syncUphold"], t["startIdxC"], t["densityC"] = 1, 0, false
	}
	return t
}

func document(typ map[string]any, eps ...map[string]any) []byte {
	list := make([]any, len(eps))
	for i, e := range eps {
		list[i] = e
	}
	typ["epInfo"] = list
	b, _ := json.Marshal(map[string]any{"version": version, "epTypes": []any{typ}})
	return b
}

// flaw changes one record so that simple-ac has to reject it. sign replaces the normal
// signing for flaws in the signature or the time.
type flaw struct {
	name, expect string
	change       func(ep map[string]any)
	sign         func(o *options, payload []byte) (string, error)
	signedOnly   bool
}

var flaws = []flaw{
	{name: "no short address", expect: "shAddr: missing", change: func(ep map[string]any) { delete(ep, "shAddr") }},
	{name: "EUI without separators", expect: "epEui does not match", change: func(ep map[string]any) { ep["epEui"] = strings.ReplaceAll(ep["epEui"].(string), "-", "") }},
	{name: "key not for this AC", expect: "encKeys: no AC key with kid", change: nil},
	{name: "tampered signature", expect: "signature not verified", signedOnly: true, sign: func(o *options, p []byte) (string, error) {
		s, err := passport.Sign(p, o.signer, o.iat)
		if err != nil {
			return "", err
		}
		// Change one character of the signature, the last part.
		i := strings.LastIndex(s, ".") + 1
		c := byte('A')
		if s[i] == 'A' {
			c = 'B'
		}
		return s[:i] + string(c) + s[i+1:], nil
	}},
	{name: "signed two hours ahead", expect: "iat lies in the future", signedOnly: true, sign: func(o *options, p []byte) (string, error) {
		return passport.Sign(p, o.signer, o.iat.Add(2*time.Hour))
	}},
	{name: "signed by an unknown manufacturer", expect: "signature not verified", signedOnly: true, sign: func(o *options, p []byte) (string, error) {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		return passport.Sign(p, k, o.iat)
	}},
}

func (o *options) build() ([]byte, error) {
	var payloads [][]byte
	var signFns []func(o *options, p []byte) (string, error)
	eui := o.firstEUI
	for i := 0; i < o.n; i++ {
		ep, nwk, err := o.endPoint(eui, i)
		if err != nil {
			return nil, err
		}
		payloads = append(payloads, document(o.typeFields(), ep))
		signFns = append(signFns, nil)
		o.lines = append(o.lines, eui.String()+":"+nwk)
		o.expect = append(o.expect, eui.String()+" accepted")
		eui++
	}
	if o.invalid {
		for i, f := range flaws {
			if f.signedOnly && o.unsigned {
				continue
			}
			ep, _, err := o.endPoint(eui, o.n+i)
			if err != nil {
				return nil, err
			}
			if f.name == "key not for this AC" {
				if o.plain {
					continue
				}
				other := o.enc
				other.KID = "not-" + o.enc.KID
				if ep["encKeys"], err = passport.EncryptKeys(other, randomKey(), ""); err != nil {
					return nil, err
				}
			}
			if f.change != nil {
				f.change(ep)
			}
			payloads = append(payloads, document(o.typeFields(), ep))
			signFns = append(signFns, f.sign)
			o.expect = append(o.expect, fmt.Sprintf("%s rejected, %s: %s", eui, f.name, f.expect))
			eui++
		}
	}

	if o.unsigned {
		// One cleartext document with every end-point in one type.
		var eps []map[string]any
		for _, p := range payloads {
			var d struct {
				EpTypes []struct {
					EpInfo []map[string]any `json:"epInfo"`
				} `json:"epTypes"`
			}
			_ = json.Unmarshal(p, &d)
			eps = append(eps, d.EpTypes[0].EpInfo[0])
		}
		var doc map[string]any
		_ = json.Unmarshal(document(o.typeFields(), eps...), &doc)
		return json.MarshalIndent(doc, "", "  ")
	}
	records := make([]string, len(payloads))
	for i, p := range payloads {
		var err error
		if signFns[i] != nil {
			records[i], err = signFns[i](o, p)
		} else {
			records[i], err = passport.Sign(p, o.signer, o.iat)
		}
		if err != nil {
			return nil, err
		}
	}
	return passport.File(version, records)
}
