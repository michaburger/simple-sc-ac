// Package passport reads mioty End-Point Passport documents in their cleartext form: one
// JSON document with an epTypes array, each type with its own epInfo array of
// end-points. The payload of one signed record of a delivered passport file has the same
// form, with one type and one end-point.
//
// Reading a document has three steps. The raw document is checked against the JSON Schema
// of its version. Every end-point is merged with the fields of its type, following
// RFC 7396 (JSON Merge Patch), into one effective record. The effective record is checked
// for what the schema cannot express: mandatory and conditional fields, and the rules for
// the key material.
//
// Every problem is reported against the end-point it belongs to, so that an import can
// accept the valid end-points of a file and give a reason for each one it rejects.
package passport

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport/jsonschema"
)

// Finding is one problem of a document or of one end-point.
type Finding struct {
	// Where is a JSON Pointer into the document for problems of the raw document, e.g.
	// "/epTypes/0/epInfo/1/shAddr", or the name of a field of the effective record, e.g.
	// "nwkKey". Empty for the document or the record as a whole.
	Where   string
	Problem string
	Warning bool // the end-point is still accepted
}

func (f Finding) String() string {
	s := f.Problem
	if f.Where != "" {
		s = f.Where + ": " + s
	}
	if f.Warning {
		s = "warning: " + s
	}
	return s
}

// Record is one end-point of a document.
type Record struct {
	// Passport is the position in the passports array of a delivered file, -1 for a
	// cleartext document.
	Passport    int
	Type, Index int    // position in the (payload) document: epTypes[Type].epInfo[Index]
	EpEUI       string // as written in the effective record, empty if missing
	// Signer is the name of the trust entry that verified the signature, IAT the signing
	// time from the protected header. Both are empty for a cleartext document.
	Signer string
	IAT    time.Time
	// Keys is the key material, from the plaintext fields or decrypted from encKeys. Set
	// only for records without errors.
	Keys Keys
	// Fields is the effective record: the type's fields with the end-point's fields
	// merged over them. Values are as returned by jsonschema.Decode.
	Fields   map[string]any
	Findings []Finding
}

// OK reports whether the record has no errors. Warnings do not count.
func (r *Record) OK() bool { return !hasError(r.Findings) }

// Document is the result of reading one passport document.
type Document struct {
	Version string
	Records []*Record
	// Findings of the document as a whole. An error here rejects every record.
	Findings []Finding
}

// OK reports whether the document as a whole is usable. Each record still has its own
// result.
func (d *Document) OK() bool { return !hasError(d.Findings) }

// Accepted returns the records that can be imported: none if the document has an error,
// otherwise every record without an error.
func (d *Document) Accepted() []*Record {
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

// Options change how strictly records are checked.
type Options struct {
	// AllowPlaintextKeys accepts key material carried as nwkKey and appKey. The
	// specification limits this representation to test and development.
	AllowPlaintextKeys bool
	// AllowUnsigned lets ReadFile accept a cleartext document, whose records carry no
	// signature. The specification requires every record to be signed.
	AllowUnsigned bool
	// LastIAT returns the iat of the record last accepted for an end-point, for the
	// anti-rollback rule of clause 6. Nil: no end-point has been accepted before.
	LastIAT func(epEui string) (time.Time, bool)
	// Keys are the AC's key-encryption keys for encKeys (clause 5).
	Keys []DecryptionKey
	// Now is the current time, nil for time.Now. For tests.
	Now func() time.Time
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Reader reads passport documents. It knows one JSON Schema per passport version.
type Reader struct {
	schemas map[string]*jsonschema.Schema
	fields  map[string]map[string]bool // per version, the fields of epTypes and epInfo entries
}

const schemaSuffix = ".schema.json"

// NewReader loads every passport-<version>.schema.json file from the root of each layer.
// A later layer replaces a version of an earlier one, so that a schema folder can
// replace or add versions of the built-in files.
func NewReader(layers ...fs.FS) (*Reader, error) {
	r := &Reader{schemas: map[string]*jsonschema.Schema{}, fields: map[string]map[string]bool{}}
	for _, fsys := range layers {
		names, err := fs.Glob(fsys, "passport-*"+schemaSuffix)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			version := strings.TrimSuffix(strings.TrimPrefix(path.Base(name), "passport-"), schemaSuffix)
			data, err := fs.ReadFile(fsys, name)
			if err != nil {
				return nil, err
			}
			s, err := jsonschema.Compile(data)
			if err != nil {
				return nil, fmt.Errorf("passport: %s: %w", name, err)
			}
			names, err := s.Properties("#/$defs/fields")
			if err != nil || len(names) == 0 {
				return nil, fmt.Errorf("passport: %s: no field list at #/$defs/fields", name)
			}
			known := map[string]bool{}
			for _, n := range names {
				known[n] = true
			}
			r.schemas[version] = s
			r.fields[version] = known
		}
	}
	if len(r.schemas) == 0 {
		return nil, fmt.Errorf("passport: no passport-<version>%s file found", schemaSuffix)
	}
	return r, nil
}

// Versions returns the passport versions the reader knows, sorted.
func (r *Reader) Versions() []string {
	out := make([]string, 0, len(r.schemas))
	for v := range r.schemas {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// Read checks a cleartext passport document and returns its effective records.
func (r *Reader) Read(data []byte, opt Options) *Document {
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
	version, ok := root["version"].(string)
	if !ok {
		return fail("/version", "missing or not a string")
	}
	doc.Version = version
	schema, ok := r.schemas[version]
	if !ok {
		return fail("/version", "passport version %q is not supported, known: %s", version, strings.Join(r.Versions(), ", "))
	}
	known := r.fields[version]

	// Build the records from whatever structure is there, so that schema errors can be
	// reported against them.
	byPos := map[[2]int]*Record{}
	types, _ := root["epTypes"].([]any)
	typeEntries := make([]map[string]any, len(types))
	for t, te := range types {
		entry, ok := te.(map[string]any)
		if !ok {
			continue
		}
		typeEntries[t] = entry
		eps, _ := entry["epInfo"].([]any)
		for i, e := range eps {
			ep, ok := e.(map[string]any)
			if !ok {
				continue
			}
			rec := &Record{Passport: -1, Type: t, Index: i, Fields: merge(withoutEpInfo(entry), ep)}
			rec.EpEUI, _ = rec.Fields["epEui"].(string)
			doc.Records = append(doc.Records, rec)
			byPos[[2]int{t, i}] = rec
		}
	}

	// Step 1: the raw document against the schema of its version. Problems inside one
	// end-point belong to that end-point, problems inside a type to all its end-points.
	for _, e := range schema.Validate(root) {
		doc.attach(byPos, Finding{Where: e.Path, Problem: e.Message})
	}
	for k := range root {
		if k != "version" && k != "epTypes" && k != "$schema" {
			doc.Findings = append(doc.Findings, Finding{Where: "/" + k, Problem: "not defined in passport " + version + ", ignored", Warning: true})
		}
	}
	for t, entry := range typeEntries {
		for _, k := range sortedKeys(entry) {
			if k != "epInfo" && !known[k] {
				doc.attach(byPos, Finding{Where: fmt.Sprintf("/epTypes/%d/%s", t, k), Problem: "not defined in passport " + version + ", kept but not used", Warning: true})
			}
		}
		eps, _ := entry["epInfo"].([]any)
		for i, e := range eps {
			ep, _ := e.(map[string]any)
			for _, k := range sortedKeys(ep) {
				if !known[k] {
					doc.attach(byPos, Finding{Where: fmt.Sprintf("/epTypes/%d/epInfo/%d/%s", t, i, k), Problem: "not defined in passport " + version + ", kept but not used", Warning: true})
				}
			}
		}
	}

	// Steps 2 and 3: the effective record. The merged record is checked against the
	// field definitions again only if the raw parts were clean, otherwise it would
	// repeat the same problems.
	for _, rec := range doc.Records {
		if rec.OK() {
			errs, err := schema.ValidateAt("#/$defs/fields", rec.Fields)
			if err != nil {
				rec.Findings = append(rec.Findings, Finding{Problem: err.Error()})
			}
			for _, e := range errs {
				rec.Findings = append(rec.Findings, Finding{Where: strings.TrimPrefix(e.Path, "/"), Problem: e.Message})
			}
		}
		rec.Findings = append(rec.Findings, checkRecord(rec.Fields, opt)...)
	}

	markDuplicates(doc.Records)
	for _, rec := range doc.Records {
		if rec.OK() {
			takeKeys(rec, opt.Keys)
		}
	}
	return doc
}

// markDuplicates rejects every record of an end-point that appears more than once: one
// document or file describes each end-point once.
func markDuplicates(records []*Record) {
	seen := map[string][]*Record{}
	for _, rec := range records {
		if rec.EpEUI != "" {
			seen[rec.EpEUI] = append(seen[rec.EpEUI], rec)
		}
	}
	for eui, recs := range seen {
		if len(recs) < 2 {
			continue
		}
		for _, rec := range recs {
			rec.Findings = append(rec.Findings, Finding{Where: "epEui", Problem: fmt.Sprintf("%s appears %d times in the document", eui, len(recs))})
		}
	}
}

// attach files a finding with the record its JSON Pointer points into. A finding inside
// a type goes to every end-point of that type, a finding that belongs to no end-point to
// the document.
func (d *Document) attach(byPos map[[2]int]*Record, f Finding) {
	parts := strings.Split(f.Where, "/")
	// parts: "", "epTypes", t, "epInfo", i, ...
	if len(parts) >= 3 && parts[1] == "epTypes" {
		t, err := strconv.Atoi(parts[2])
		if err == nil {
			if len(parts) >= 5 && parts[3] == "epInfo" {
				if i, err := strconv.Atoi(parts[4]); err == nil {
					if rec, ok := byPos[[2]int{t, i}]; ok {
						rec.Findings = append(rec.Findings, f)
						return
					}
				}
			}
			attached := false
			for _, rec := range d.Records {
				if rec.Type == t {
					rec.Findings = append(rec.Findings, f)
					attached = true
				}
			}
			if attached {
				return
			}
		}
	}
	d.Findings = append(d.Findings, f)
}

func withoutEpInfo(entry map[string]any) map[string]any {
	out := make(map[string]any, len(entry))
	for k, v := range entry {
		if k != "epInfo" {
			out[k] = v
		}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func hasError(fs []Finding) bool {
	for _, f := range fs {
		if !f.Warning {
			return true
		}
	}
	return false
}
