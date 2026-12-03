package passport

import (
	"strings"
)

// Rules of End-Point Passport 1.0 that the JSON Schema cannot express, because they
// apply to the effective record after the merge. Clause numbers refer to that version.

// mandatory fields of every effective record (clause 3, Table 1).
var mandatory = []string{"epClass", "profile", "protocolDescriptor", "epEui", "shAddr"}

// allianceDescriptors are the protocol descriptors below "mioty" (clause 10.2).
var allianceDescriptors = map[string]bool{
	"mioty.blueprint":    true,
	"mioty.iolink":       true,
	"mioty.omsovermioty": true,
}

// checkRecord checks one effective record.
func checkRecord(f map[string]any, opt Options) []Finding {
	var out []Finding
	bad := func(where, problem string) { out = append(out, Finding{Where: where, Problem: problem}) }
	warn := func(where, problem string) { out = append(out, Finding{Where: where, Problem: problem, Warning: true}) }
	has := func(k string) bool { _, ok := f[k]; return ok }

	for _, k := range mandatory {
		if !has(k) {
			bad(k, "missing, mandatory for every end-point (clause 3)")
		}
	}

	class, _ := f["epClass"].(string)
	if class == "b" || class == "c" {
		if !has("syncUphold") {
			bad("syncUphold", "missing, mandatory for class "+class+" (clause 3)")
		}
	}
	if class == "c" {
		for _, k := range []string{"startIdxC", "densityC"} {
			if !has(k) {
				bad(k, "missing, mandatory for class c (clause 3)")
			}
		}
	}

	if pd, ok := f["protocolDescriptor"].(string); ok {
		level1, _, _ := strings.Cut(pd, ".")
		switch {
		case level1 == "example":
			bad("protocolDescriptor", pd+": the name example is reserved for documentation, not for end-points (clause 10.3)")
		case level1 == "mioty" && !allianceDescriptors[pd]:
			bad("protocolDescriptor", pd+": not a protocol descriptor defined by the mioty Alliance (clause 10.2)")
		}
		if pd == "mioty.blueprint" && !has("blueprint") {
			bad("blueprint", "missing, mandatory with protocolDescriptor mioty.blueprint (clause 3)")
		}
		if pd != "mioty.blueprint" && has("blueprint") {
			warn("blueprint", "ignored, only used with protocolDescriptor mioty.blueprint")
		}
	}

	// Key material: either unencrypted as nwkKey and, where used, appKey, or encrypted
	// as encKeys, never both (clauses 3 and 5).
	plain := has("nwkKey") || has("appKey")
	switch {
	case plain && has("encKeys"):
		bad("encKeys", "nwkKey and appKey on the one side and encKeys on the other are mutually exclusive (clause 3)")
	case !plain && !has("encKeys"):
		bad("", "no key material: want encKeys, or nwkKey for test and development (clause 5)")
	case has("appKey") && !has("nwkKey"):
		bad("nwkKey", "missing, appKey is given unencrypted, so nwkKey has to be as well (clause 3)")
	}
	if plain && !has("encKeys") && !opt.AllowPlaintextKeys {
		bad("nwkKey", "unencrypted key material is for test and development only (clause 5), allow_plaintext_keys in [passport] is off")
	}
	for _, k := range []string{"nwkKey", "appKey"} {
		if s, ok := f[k].(string); ok && strings.Trim(s, "0") == "" {
			warn(k, "all zero, not a usable key")
		}
	}
	if has("keyId") && !has("encKeys") {
		bad("keyId", "only allowed together with encKeys (clause 3)")
	}
	return out
}
