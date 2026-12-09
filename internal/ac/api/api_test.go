package api

import (
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
)

func TestEmptyListsAreArrays(t *testing.T) {
	srv, _, _ := newAC(t, node.Config{})
	base := srv.URL + "/api/"
	for _, path := range []string{"endpoints", "uplinks", "downlinks", "servicecenters", "manufacturers", "passports",
		"passportkeys", "blueprints", "endpoints/02-00-00-00-00-00-00-31/downlinks", "endpoints/02-00-00-00-00-00-00-31/dlreports"} {
		if code, got := do(t, "GET", base+path, "", ""); code != 200 || strings.TrimSpace(got) != "[]" {
			t.Errorf("%s: %d %q, want []", path, code, got)
		}
	}
	if _, st := do(t, "GET", base+"status", "", ""); strings.Contains(st, "null") || !strings.Contains(st, `"serviceCenters": []`) {
		t.Errorf("status: %s", st)
	}
	code, ep := do(t, "POST", base+"endpoints", "application/json",
		`{"epEui":"02-00-00-00-00-00-00-31","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"z","preAttach":true,"shAddr":"1A2B"}`)
	if code != 201 || !strings.Contains(ep, `"shAddr": "1A2B"`) || !strings.Contains(ep, `"registrations": []`) {
		t.Errorf("end-point: %d %s", code, ep)
	}
}
