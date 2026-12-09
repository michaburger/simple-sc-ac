package passport

import (
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/go-jose/go-jose/v4"

	"github.com/michaburger/simple-sc-ac/schemas"
)

// testKEK is a pre-shared key-encryption key generated for the tests, jwe the key
// material of a test end-point encrypted with it.
var (
	testKEK  = DecryptionKey{KID: "1", Alg: AlgA256KW, AES: randomBytes(32)}
	jwe      = encryptKeys(testKEK, `{"nwkKey":"0123456789ABCDEF0123456789ABCDEF"}`)
	testKEK2 = DecryptionKey{KID: "2", Alg: AlgA256KW, AES: randomBytes(32)}
	jwe2     = encryptKeys(testKEK2, `{"nwkKey":"00112233445566778899AABBCCDDEEFF"}`)
)

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// encryptKeys produces an encKeys value as a manufacturer would (clause 5).
func encryptKeys(k DecryptionKey, keyObject string) string {
	var rcpt jose.Recipient
	if k.Alg == AlgRSA {
		rcpt = jose.Recipient{Algorithm: jose.RSA_OAEP_256, Key: &k.RSA.PublicKey, KeyID: k.KID}
	} else {
		rcpt = jose.Recipient{Algorithm: jose.A256KW, Key: k.AES, KeyID: k.KID}
	}
	enc, err := jose.NewEncrypter(jose.A256GCM, rcpt, nil)
	if err != nil {
		panic(err)
	}
	obj, err := enc.Encrypt([]byte(keyObject))
	if err != nil {
		panic(err)
	}
	s, err := obj.CompactSerialize()
	if err != nil {
		panic(err)
	}
	return s
}

// withKeys adds the test key-encryption key to the options.
func withKeys(o Options) Options {
	o.Keys = append(o.Keys, testKEK, testKEK2)
	return o
}

func reader(t *testing.T) *Reader {
	t.Helper()
	r, err := NewReader(schemas.FS)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// doc builds a document with one type and the given end-points.
func doc(t *testing.T, typ map[string]any, eps ...map[string]any) []byte {
	t.Helper()
	list := make([]any, len(eps))
	for i, e := range eps {
		list[i] = e
	}
	typ["epInfo"] = list
	b, err := json.Marshal(map[string]any{"version": "1.0", "epTypes": []any{typ}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func baseType() map[string]any {
	return map[string]any{"epClass": "a", "profile": "eu868", "protocolDescriptor": "acme.sensor"}
}

func baseEP(eui string) map[string]any {
	return map[string]any{"epEui": eui, "shAddr": "1A2B", "encKeys": jwe}
}

// findings returns the findings of a record as strings, for messages.
func findings(r *Record) string {
	parts := make([]string, len(r.Findings))
	for i, f := range r.Findings {
		parts[i] = f.String()
	}
	return strings.Join(parts, "; ")
}

func hasFinding(fs []Finding, where, problem string) bool {
	for _, f := range fs {
		if f.Where == where && strings.Contains(f.Problem, problem) {
			return true
		}
	}
	return false
}

// The example "one file, two end-point types, one field overridden" of the
// specification, with a blueprint object added to the mioty.blueprint type and a company
// descriptor in place of the reserved name example, both of which the example itself
// would fail on.
var twoTypes = `{
  "version": "1.0",
  "epTypes": [
    {
      "epClass": "a",
      "profile": "eu868",
      "protocolDescriptor": "mioty.blueprint",
      "blueprint": {"typeEui": "70-B3-D5-FF-FE-00-00-01"},
      "hdrMode": 2,
      "epMeta": { "orderNo": "ABC-123" },
      "epInfo": [
        { "epEui": "70-B3-D5-67-12-34-56-78", "shAddr": "1A2B", "encKeys": "` + jwe + `" },
        { "epEui": "70-B3-D5-67-12-34-56-79", "shAddr": "1A2C", "hdrMode": 8, "encKeys": "` + jwe + `" }
      ]
    },
    {
      "epClass": "b",
      "profile": "eu868",
      "protocolDescriptor": "acme.sensor.v2",
      "syncUphold": 4096,
      "epInfo": [
        { "epEui": "70-B3-D5-67-12-34-56-7A", "shAddr": "1A2D", "keyId": "2", "keyGen": "3", "encKeys": "` + jwe2 + `" }
      ]
    }
  ],
  "$schema": "./mioty-ep-provisioning.schema.json"
}`

func TestTwoTypesOverride(t *testing.T) {
	d := reader(t).Read([]byte(twoTypes), withKeys(Options{}))
	if !d.OK() || len(d.Records) != 3 {
		t.Fatalf("document: %v, %d records", d.Findings, len(d.Records))
	}
	for _, r := range d.Records {
		if !r.OK() {
			t.Fatalf("%s: %s", r.EpEUI, findings(r))
		}
	}
	if len(accepted(d)) != 3 {
		t.Fatal("want 3 accepted records")
	}
	num := func(r *Record, k string) string { return string(r.Fields[k].(json.Number)) }
	if got := num(d.Records[0], "hdrMode"); got != "2" {
		t.Errorf("first end-point keeps the type's hdrMode, got %s", got)
	}
	if got := num(d.Records[1], "hdrMode"); got != "8" {
		t.Errorf("second end-point overrides hdrMode, got %s", got)
	}
	if got := d.Records[1].Fields["epMeta"].(map[string]any)["orderNo"]; got != "ABC-123" {
		t.Errorf("epMeta is inherited, got %v", got)
	}
	if _, ok := d.Records[0].Fields["epInfo"]; ok {
		t.Error("the effective record must not carry epInfo")
	}
	r := d.Records[2]
	if r.EpEUI != "70-B3-D5-67-12-34-56-7A" || r.Type != 1 || r.Index != 0 || r.Fields["keyId"] != "2" || r.Fields["epClass"] != "b" {
		t.Errorf("third record: %+v", r)
	}
}

func TestMergeObjectsKeyByKey(t *testing.T) {
	typ := baseType()
	typ["epMeta"] = map[string]any{"orderNo": "A", "line": "1", "drop": "x"}
	typ["calib"] = map[string]any{"tempOffset": -1.2}
	ep := baseEP("70-B3-D5-67-12-34-56-78")
	ep["epMeta"] = map[string]any{"line": "2", "lot": "L7", "drop": nil}
	ep["calib"] = map[string]any{"humOffset": 0.5}
	d := reader(t).Read(doc(t, typ, ep), withKeys(Options{}))
	r := d.Records[0]
	if !r.OK() {
		t.Fatal(findings(r))
	}
	meta := r.Fields["epMeta"].(map[string]any)
	if meta["orderNo"] != "A" || meta["line"] != "2" || meta["lot"] != "L7" || len(meta) != 3 {
		t.Errorf("epMeta: %v", meta)
	}
	if calib := r.Fields["calib"].(map[string]any); len(calib) != 2 {
		t.Errorf("calib: %v", calib)
	}
}

func TestMergeDoesNotShareState(t *testing.T) {
	typ := map[string]any{"epMeta": map[string]any{"a": "1"}, "list": []any{"x"}}
	m := merge(typ, map[string]any{"epMeta": map[string]any{"b": "2"}})
	m["epMeta"].(map[string]any)["a"] = "changed"
	m["list"].([]any)[0] = "changed"
	if typ["epMeta"].(map[string]any)["a"] != "1" || typ["list"].([]any)[0] != "x" {
		t.Fatal("merge changed its input")
	}
	// An array is replaced, not merged (RFC 7396).
	m = merge(map[string]any{"l": []any{1, 2}}, map[string]any{"l": []any{3}})
	if len(m["l"].([]any)) != 1 {
		t.Fatal("arrays are replaced outright")
	}
}

func TestRawErrorsBelongToTheirEndPoint(t *testing.T) {
	bad := baseEP("70-b3-d5-67-12-34-56-79") // lower case
	d := reader(t).Read(doc(t, baseType(), baseEP("70-B3-D5-67-12-34-56-78"), bad), withKeys(Options{}))
	if !d.OK() {
		t.Fatal(d.Findings)
	}
	if !d.Records[0].OK() {
		t.Errorf("first end-point is valid: %s", findings(d.Records[0]))
	}
	if d.Records[1].OK() || !hasFinding(d.Records[1].Findings, "/epTypes/0/epInfo/1/epEui", "does not match") {
		t.Errorf("second end-point: %s", findings(d.Records[1]))
	}
	if len(accepted(d)) != 1 {
		t.Error("want one accepted record")
	}
}

func TestTypeErrorsBelongToEveryEndPointOfTheType(t *testing.T) {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(twoTypes), &parsed); err != nil {
		t.Fatal(err)
	}
	parsed["epTypes"].([]any)[0].(map[string]any)["hdrMode"] = 4
	b, _ := json.Marshal(parsed)
	d := reader(t).Read(b, withKeys(Options{}))
	// The second end-point overrides hdrMode, but the type's own value is still invalid
	// and part of the signed record of every end-point of the type. The other type is
	// not affected.
	for i, want := range []bool{false, false, true} {
		if d.Records[i].OK() != want {
			t.Errorf("record %d: OK %v, findings %s", i, d.Records[i].OK(), findings(d.Records[i]))
		}
	}
	if !hasFinding(d.Records[0].Findings, "/epTypes/0/hdrMode", "want one of [2,8]") {
		t.Error(findings(d.Records[0]))
	}
}

func TestEffectiveRecordRules(t *testing.T) {
	cases := []struct {
		name   string
		typ    func(map[string]any)
		ep     func(map[string]any)
		opt    Options
		where  string
		reason string
	}{
		{"epEui missing", nil, func(e map[string]any) { delete(e, "epEui") }, withKeys(Options{}), "epEui", "mandatory for every end-point"},
		{"shAddr missing", nil, func(e map[string]any) { delete(e, "shAddr") }, withKeys(Options{}), "shAddr", "mandatory"},
		{"blueprint missing", func(t map[string]any) { t["protocolDescriptor"] = "mioty.blueprint" }, nil, withKeys(Options{}), "blueprint", "mioty.blueprint"},
		{"class b without syncUphold", func(t map[string]any) { t["epClass"] = "b" }, nil, withKeys(Options{}), "syncUphold", "class b"},
		{"class c without startIdxC", func(t map[string]any) { t["epClass"] = "c"; t["syncUphold"] = 1; t["densityC"] = true }, nil, withKeys(Options{}), "startIdxC", "class c"},
		{"class c without densityC", func(t map[string]any) { t["epClass"] = "c"; t["syncUphold"] = 1; t["startIdxC"] = 3 }, nil, withKeys(Options{}), "densityC", "class c"},
		{"reserved name example", func(t map[string]any) { t["protocolDescriptor"] = "example.sensor.v2" }, nil, withKeys(Options{}), "protocolDescriptor", "reserved"},
		{"unknown mioty descriptor", func(t map[string]any) { t["protocolDescriptor"] = "mioty.lorem" }, nil, withKeys(Options{}), "protocolDescriptor", "not a protocol descriptor defined"},
		{"both key forms", nil, func(e map[string]any) { e["nwkKey"] = "0123456789ABCDEF0123456789ABCDEF" }, withKeys(Options{AllowPlaintextKeys: true}), "encKeys", "mutually exclusive"},
		{"no keys", nil, func(e map[string]any) { delete(e, "encKeys") }, withKeys(Options{}), "", "no key material"},
		{"appKey alone", nil, func(e map[string]any) { delete(e, "encKeys"); e["appKey"] = "0123456789ABCDEF0123456789ABCDEF" }, withKeys(Options{AllowPlaintextKeys: true}), "nwkKey", "appKey is given"},
		{"plaintext not allowed", nil, func(e map[string]any) { delete(e, "encKeys"); e["nwkKey"] = "0123456789ABCDEF0123456789ABCDEF" }, withKeys(Options{}), "nwkKey", "allow_plaintext_keys"},
		{"keyId without encKeys", nil, func(e map[string]any) {
			delete(e, "encKeys")
			e["nwkKey"] = "0123456789ABCDEF0123456789ABCDEF"
			e["keyId"] = "1"
		}, withKeys(Options{AllowPlaintextKeys: true}), "keyId", "only allowed together with encKeys"},
		{"lower case key", nil, func(e map[string]any) { delete(e, "encKeys"); e["nwkKey"] = "0123456789abcdef0123456789abcdef" }, withKeys(Options{AllowPlaintextKeys: true}), "/epTypes/0/epInfo/0/nwkKey", "does not match"},
		{"nested epInfo", nil, func(e map[string]any) { e["epInfo"] = []any{} }, withKeys(Options{}), "/epTypes/0/epInfo/0", "must not contain"},
		{"profile on the end-point only", func(t map[string]any) { delete(t, "profile") }, func(e map[string]any) { e["profile"] = "eu868" }, withKeys(Options{}), "/epTypes/0/profile", "missing, required"},
		{"negative counter", nil, func(e map[string]any) { e["packetCnt"] = -1 }, withKeys(Options{}), "/epTypes/0/epInfo/0/packetCnt", "at least 0"},
		{"protocol descriptor upper case", func(t map[string]any) { t["protocolDescriptor"] = "Acme.sensor" }, nil, withKeys(Options{}), "/epTypes/0/protocolDescriptor", "does not match"},
	}
	r := reader(t)
	for _, c := range cases {
		typ, ep := baseType(), baseEP("70-B3-D5-67-12-34-56-78")
		if c.typ != nil {
			c.typ(typ)
		}
		if c.ep != nil {
			c.ep(ep)
		}
		d := r.Read(doc(t, typ, ep), c.opt)
		if len(d.Records) != 1 {
			t.Errorf("%s: %d records, document %v", c.name, len(d.Records), d.Findings)
			continue
		}
		rec := d.Records[0]
		if rec.OK() || !hasFinding(rec.Findings, c.where, c.reason) {
			t.Errorf("%s: want %q: ...%s..., got %s", c.name, c.where, c.reason, findings(rec))
		}
	}
}

func TestValidVariants(t *testing.T) {
	cases := []struct {
		name string
		typ  func(map[string]any)
		ep   func(map[string]any)
		opt  Options
	}{
		{"plaintext keys allowed", nil, func(e map[string]any) {
			delete(e, "encKeys")
			e["nwkKey"] = "0123456789ABCDEF0123456789ABCDEF"
			e["appKey"] = "FEDCBA9876543210FEDCBA9876543210"
		}, withKeys(Options{AllowPlaintextKeys: true})},
		{"class c complete", func(t map[string]any) {
			t["epClass"] = "c"
			t["syncUphold"] = 4096
			t["startIdxC"] = 3
			t["densityC"] = false
		}, nil, withKeys(Options{})},
		{"alliance descriptor", func(t map[string]any) { t["protocolDescriptor"] = "mioty.iolink" }, nil, withKeys(Options{})},
		{"epClass on the end-point overrides", nil, func(e map[string]any) { e["epClass"] = "z" }, withKeys(Options{})},
		{"keyId with encKeys", nil, func(e map[string]any) { e["keyId"] = "1"; e["keyGen"] = "1" }, withKeys(Options{})},
	}
	r := reader(t)
	for _, c := range cases {
		typ, ep := baseType(), baseEP("70-B3-D5-67-12-34-56-78")
		if c.typ != nil {
			c.typ(typ)
		}
		if c.ep != nil {
			c.ep(ep)
		}
		d := r.Read(doc(t, typ, ep), c.opt)
		if len(accepted(d)) != 1 {
			t.Errorf("%s: document %v, record %s", c.name, d.Findings, findings(d.Records[0]))
		}
	}
}

func TestWarnings(t *testing.T) {
	typ := baseType()
	typ["vendorThing"] = 1
	typ["blueprint"] = map[string]any{}
	ep := baseEP("70-B3-D5-67-12-34-56-78")
	delete(ep, "encKeys")
	ep["nwkKey"] = "00000000000000000000000000000000"
	b := doc(t, typ, ep)
	b = []byte(strings.Replace(string(b), `"version"`, `"comment":"x","version"`, 1))
	d := reader(t).Read(b, withKeys(Options{AllowPlaintextKeys: true}))
	r := d.Records[0]
	if !d.OK() || !r.OK() {
		t.Fatalf("warnings only: %v / %s", d.Findings, findings(r))
	}
	for _, w := range []string{"/epTypes/0/vendorThing", "blueprint", "nwkKey"} {
		if !hasFinding(r.Findings, w, "") {
			t.Errorf("want a warning at %s, got %s", w, findings(r))
		}
	}
	if !hasFinding(d.Findings, "/comment", "ignored") {
		t.Errorf("want a warning for the unknown top-level member, got %v", d.Findings)
	}
	if r.Fields["vendorThing"] == nil {
		t.Error("unknown fields stay in the record")
	}
}

func TestDuplicateEndPoint(t *testing.T) {
	eui := "70-B3-D5-67-12-34-56-78"
	d := reader(t).Read(doc(t, baseType(), baseEP(eui), baseEP(eui)), withKeys(Options{}))
	if len(accepted(d)) != 0 {
		t.Fatal("both records of a duplicated end-point are rejected")
	}
	if !hasFinding(d.Records[1].Findings, "epEui", "appears 2 times") {
		t.Error(findings(d.Records[1]))
	}
}

func TestDocumentErrors(t *testing.T) {
	cases := map[string]string{
		`not json`:                             "json",
		`[]`:                                   "want a JSON object",
		`{"epTypes": []}`:                      "missing or not a string",
		`{"version": "2.0", "epTypes": []}`:    "not supported, known: 1.0",
		`{"version": "1.0", "version": "1.0"}`: "appears twice",
		`{"version": "1.0"}`:                   "missing, required",
		`{"version": "1.0", "epTypes": []}`:    "at least 1 items",
		`{"version": "1.0", "epTypes": [{"epInfo": []}]}`: "at least 1 items",
	}
	r := reader(t)
	for in, want := range cases {
		d := r.Read([]byte(in), withKeys(Options{}))
		if d.OK() || len(accepted(d)) != 0 || !hasFinding(d.Findings, d.Findings[0].Where, want) {
			t.Errorf("%s: want a document error ...%s..., got %v", in, want, d.Findings)
		}
	}
}

func TestSchemaLayers(t *testing.T) {
	builtin, err := schemas.FS.Open("passport-1.0.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	builtin.Close()
	data, _ := schemas.FS.ReadFile("passport-1.0.schema.json")

	// A schema folder adds a version.
	r, err := NewReader(schemas.FS, fstest.MapFS{"passport-1.1.schema.json": {Data: data}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Versions(), ","); got != "1.0,1.1" {
		t.Fatalf("versions %s", got)
	}
	b := []byte(strings.Replace(twoTypes, `"version": "1.0"`, `"version": "1.1"`, 1))
	if d := r.Read(b, withKeys(Options{})); len(accepted(d)) != 3 {
		t.Fatalf("version 1.1: %v", d.Findings)
	}

	// A schema with a keyword the validator does not implement is refused.
	bad := fstest.MapFS{"passport-1.0.schema.json": {Data: []byte(`{"$defs": {"fields": {"properties": {"a": {}}}}, "if": {}}`)}}
	if _, err := NewReader(schemas.FS, bad); err == nil {
		t.Fatal("want an error for an unsupported keyword")
	}
	if _, err := NewReader(fstest.MapFS{}); err == nil {
		t.Fatal("want an error without any schema")
	}
}

// accepted returns the records that can be imported: none if the document has an error,
// otherwise every record without an error.
func accepted(d *Document) []*Record {
	if !d.OK() {
		return nil
	}
	var out []*Record
	for _, r := range d.Records {
		if r.OK() {
			out = append(out, r)
		}
	}
	return out
}
