package passport

import (
	"crypto/ecdsa"
	"crypto/x509"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport/jsonschema"
)

// MaxFutureIAT is how far an iat may lie in the future. A record signed with a clock
// far ahead would block every later record of its end-point through the iat rule.
const MaxFutureIAT = time.Hour

// ReadFile reads a passport file as it is delivered (clause 6): the member version and
// one array, passports, with one JWS compact serialization per end-point. Every record is
// verified against the trust entries, its payload is read as a single-end-point document
// and its iat is checked against Options.LastIAT. A cleartext document (with epTypes
// instead of passports) is accepted only with Options.AllowUnsigned.
func (r *Reader) ReadFile(data []byte, trust *Trust, opt Options) *Document {
	doc := &Document{}
	fail := func(where, format string, args ...any) *Document {
		doc.Findings = append(doc.Findings, Finding{Where: where, Problem: fmt.Sprintf(format, args...)})
		return doc
	}
	v, err := jsonschema.Decode(data)
	if err != nil {
		return fail("", "%v", err)
	}
	root, ok := v.(map[string]any)
	if !ok {
		return fail("", "want a JSON object")
	}
	if _, delivered := root["passports"]; !delivered {
		if _, clear := root["epTypes"]; clear {
			if !opt.AllowUnsigned {
				return fail("", "cleartext document without signatures: a delivered passport file carries one signed record per end-point in passports (clause 6), allow_unsigned in [passport] is off")
			}
			return r.Read(data, opt)
		}
		return fail("/passports", "missing, required")
	}

	version, ok := root["version"].(string)
	if !ok {
		return fail("/version", "missing or not a string")
	}
	doc.Version = version
	if _, ok := r.schemas[version]; !ok {
		return fail("/version", "passport version %q is not supported, known: %s", version, strings.Join(r.Versions(), ", "))
	}
	for _, k := range sortedKeys(root) {
		if k != "version" && k != "passports" && k != "$schema" {
			doc.Findings = append(doc.Findings, Finding{Where: "/" + k, Problem: "not defined in passport " + version + ", ignored", Warning: true})
		}
	}
	list, ok := root["passports"].([]any)
	if !ok {
		return fail("/passports", "want an array of JWS compact serializations")
	}
	if len(list) == 0 {
		return fail("/passports", "no records")
	}

	now := opt.now()
	for i, el := range list {
		rec := r.readSigned(i, el, version, trust, opt)
		if !rec.IAT.IsZero() {
			checkIAT(rec, now, opt)
		}
		doc.Records = append(doc.Records, rec)
	}
	markDuplicates(doc.Records)
	for _, rec := range doc.Records {
		if !rec.OK() {
			rec.Keys = Keys{} // keys only for records that can be imported
		}
	}
	return doc
}

// readSigned verifies one element of passports and reads its payload.
func (r *Reader) readSigned(i int, el any, version string, trust *Trust, opt Options) *Record {
	rec := &Record{Passport: i}
	at := fmt.Sprintf("/passports/%d", i)
	bad := func(format string, args ...any) *Record {
		rec.Findings = append(rec.Findings, Finding{Where: at, Problem: fmt.Sprintf(format, args...)})
		return rec
	}

	s, ok := el.(string)
	if !ok {
		return bad("want a JWS compact serialization, got %T", el)
	}
	jws, err := jose.ParseSignedCompact(s, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil {
		return bad("not a JWS compact serialization signed with ES256 (clause 6): %v", err)
	}
	header := jws.Signatures[0].Protected

	iat, err := numericDate(header.ExtraHeaders["iat"])
	if err != nil {
		return bad("iat in the protected header: %v (clause 6)", err)
	}

	payload, signer, err := verify(jws, header, iat, trust)
	if err != nil {
		return bad("%v", err)
	}
	rec.Signer, rec.IAT = signer, iat

	// The payload is a single-end-point document (clause 6).
	sub := r.Read(payload, opt)
	// JSON Pointers point into the payload. Field names of the effective record and
	// findings of the record as a whole stay as they are.
	prefix := func(f Finding) Finding {
		if strings.HasPrefix(f.Where, "/") {
			f.Where = at + "/payload" + f.Where
		}
		return f
	}
	for _, f := range sub.Findings {
		f = prefix(f)
		if f.Where == "" {
			f.Where = at + "/payload"
		}
		rec.Findings = append(rec.Findings, f)
	}
	if len(sub.Records) != 1 {
		if sub.OK() {
			bad("the payload describes %d end-points, a signed record carries exactly one (clause 6)", len(sub.Records))
		}
		return rec
	}
	one := sub.Records[0]
	rec.Type, rec.Index, rec.EpEUI, rec.Fields, rec.Keys = one.Type, one.Index, one.EpEUI, one.Fields, one.Keys
	for _, f := range one.Findings {
		rec.Findings = append(rec.Findings, prefix(f))
	}
	if sub.Version != version {
		rec.Findings = append(rec.Findings, Finding{Where: at + "/payload/version", Problem: fmt.Sprintf("%q, the file says %q", sub.Version, version), Warning: true})
	}
	return rec
}

// verify checks the signature against the manufacturer verification keys, then against
// the certificate chain in x5c up to a trust anchor. It returns the payload and the name
// of the trust entry that verified it. A key known only from x5c is never trusted.
func verify(jws *jose.JSONWebSignature, header jose.Header, iat time.Time, trust *Trust) ([]byte, string, error) {
	for _, k := range trust.keys() {
		if payload, err := jws.Verify(k.Key); err == nil {
			return payload, k.Name, nil
		}
	}

	var why string
	anchors := trust.anchors()
	switch {
	case len(anchors) == 0:
		why = "no trust anchor is configured for the certificate in x5c"
	default:
		roots := x509.NewCertPool()
		for _, a := range anchors {
			roots.AddCert(a.Cert)
		}
		// The chain is checked at the time of signing, so that a file stays importable
		// after the signing certificate has expired.
		chains, err := header.Certificates(x509.VerifyOptions{
			Roots:       roots,
			CurrentTime: iat,
			KeyUsages:   []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
		})
		switch {
		case errors.Is(err, jose.ErrMissingX5cHeader):
			why = "the record has no x5c certificate"
		case err != nil:
			why = "the certificate in x5c does not chain to a trust anchor: " + err.Error()
		default:
			leaf := chains[0][0]
			pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
			if !ok {
				why = "the certificate in x5c has no ECDSA key"
				break
			}
			payload, err := jws.Verify(pub)
			if err != nil {
				why = "the signature does not match the certificate in x5c"
				break
			}
			root := chains[0][len(chains[0])-1]
			for _, a := range anchors {
				if a.Cert.Equal(root) {
					return payload, a.Name, nil
				}
			}
			return payload, root.Subject.String(), nil
		}
	}
	if len(trust.keys()) == 0 {
		return nil, "", fmt.Errorf("signature not verified: no manufacturer key is configured, and %s (clause 6)", why)
	}
	return nil, "", fmt.Errorf("signature not verified: no manufacturer key matches, and %s (clause 6)", why)
}

// numericDate reads a NumericDate (RFC 7519): seconds since the epoch, possibly with a
// fraction.
func numericDate(v any) (time.Time, error) {
	if v == nil {
		return time.Time{}, errors.New("missing")
	}
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return time.Time{}, fmt.Errorf("want a NumericDate, got %v", v)
	}
	sec, frac := math.Modf(f)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC(), nil
}

// checkIAT applies the anti-rollback rule of clause 6: a record older than the one last
// accepted for the same end-point is refused. A record with the same iat is the same
// record again and accepted.
func checkIAT(rec *Record, now time.Time, opt Options) {
	if rec.IAT.After(now.Add(MaxFutureIAT)) {
		rec.Findings = append(rec.Findings, Finding{Where: "iat", Problem: fmt.Sprintf("%s lies more than %s in the future", rec.IAT.Format(time.RFC3339), MaxFutureIAT)})
	}
	if opt.LastIAT == nil || rec.EpEUI == "" {
		return
	}
	if last, ok := opt.LastIAT(rec.EpEUI); ok && rec.IAT.Before(last) {
		rec.Findings = append(rec.Findings, Finding{Where: "iat", Problem: fmt.Sprintf("%s is older than the record last accepted for this end-point (%s), clause 6", rec.IAT.Format(time.RFC3339), last.Format(time.RFC3339))})
	}
}
