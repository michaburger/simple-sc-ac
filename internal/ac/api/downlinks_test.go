package api

import (
	"strings"
	"testing"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
)

func TestDownlinkEndpoints(t *testing.T) {
	srv, _, _ := newAC(t, node.Config{})
	ep := "02-00-00-00-00-00-00-21"
	if code, body := do(t, "POST", srv.URL+"/api/endpoints", "application/json", `{"epEui":"`+ep+`","nwkKey":"000102030405060708090A0B0C0D0E0F"}`); code != 201 && code != 200 {
		t.Fatalf("add end-point: %d %s", code, body)
	}
	url := srv.URL + "/api/endpoints/" + ep + "/downlinks"
	for name, c := range map[string]struct {
		body string
		code int
		want string
	}{
		"unknown end-point": {`{"data":"01"}`, 404, ""},
		"no data":           {`{}`, 422, "userData is empty"},
		"not hex":           {`{"data":"XY"}`, 422, "not hex"},
		"counters differ":   {`{"userData":["01","02"],"packetCnt":[5]}`, 422, "packetCnt has 1"},
		"two without cnt":   {`{"userData":["01","02"]}`, 422, "one packetCnt each"},
		"unknown field":     {`{"data":"01","queue":1}`, 400, "unknown field"},
		"presched, no SC":   {`{"data":"01","presched":true}`, 409, "no connected Service Center"},
	} {
		u := url
		if name == "unknown end-point" {
			u = srv.URL + "/api/endpoints/02-00-00-00-00-00-00-99/downlinks"
		}
		code, body := do(t, "POST", u, "application/json", c.body)
		if code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	code, body := do(t, "POST", url, "application/json", `{"data":"0102","format":2}`)
	if code != 201 || !strings.Contains(body, `"state": "held"`) || !strings.Contains(body, `"queId": 1`) {
		t.Fatalf("held downlink: %d %s", code, body)
	}
	if code, body := do(t, "GET", url+"?state=held", "", ""); code != 200 || !strings.Contains(body, `"0102"`) {
		t.Fatalf("list: %d %s", code, body)
	}
	if code, body := do(t, "DELETE", url+"/1", "", ""); code != 200 || !strings.Contains(body, `"state": "revoked"`) {
		t.Fatalf("revoke: %d %s", code, body)
	}
	if code, _ := do(t, "DELETE", url+"/1", "", ""); code != 409 {
		t.Fatalf("revoke twice: %d", code)
	}
	if code, _ := do(t, "DELETE", url+"/7", "", ""); code != 404 {
		t.Fatalf("revoke unknown: %d", code)
	}
	if code, body := do(t, "GET", srv.URL+"/api/endpoints/"+ep+"/dlreports", "", ""); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("reports: %d %s", code, body)
	}
}

// The size limit (400), class z (422) and the warning for class b and c (class A delivery).
func TestDownlinkLimits(t *testing.T) {
	srv, _, _ := newAC(t, node.Config{DLMaxBytes: 4})
	for eui, class := range map[string]string{"02-00-00-00-00-00-00-22": "a", "02-00-00-00-00-00-00-23": "c", "02-00-00-00-00-00-00-24": "z"} {
		body := `{"epEui":"` + eui + `","nwkKey":"000102030405060708090A0B0C0D0E0F","class":"` + class + `"`
		if class == "z" {
			body += `,"preAttach":true,"shAddr":"0024"`
		}
		if code, b := do(t, "POST", srv.URL+"/api/endpoints", "application/json", body+"}"); code != 201 {
			t.Fatalf("add %s: %d %s", class, code, b)
		}
	}
	url := func(eui string) string { return srv.URL + "/api/endpoints/" + eui + "/downlinks" }
	if code, body := do(t, "POST", url("02-00-00-00-00-00-00-22"), "", `{"data":"0102030405"}`); code != 400 || !strings.Contains(body, "5 bytes, the limit is 4") {
		t.Fatalf("too large: %d %s", code, body)
	}
	if code, body := do(t, "POST", url("02-00-00-00-00-00-00-22"), "", `{"data":"01020304"}`); code != 201 || strings.Contains(body, "warning") || !strings.Contains(body, `"dlClass": "a"`) {
		t.Fatalf("at the limit: %d %s", code, body)
	}
	if code, body := do(t, "POST", url("02-00-00-00-00-00-00-24"), "", `{"data":"01"}`); code != 422 || !strings.Contains(body, "class z") {
		t.Fatalf("class z: %d %s", code, body)
	}
	code, body := do(t, "POST", url("02-00-00-00-00-00-00-23"), "", `{"data":"01"}`)
	if code != 201 || !strings.Contains(body, `"warning": "`+node.WarnClassA+`"`) || !strings.Contains(body, `"dlClass": "a"`) {
		t.Fatalf("class c: %d %s", code, body)
	}
	if code, body := do(t, "GET", url("02-00-00-00-00-00-00-23"), "", ""); code != 200 || !strings.Contains(body, node.WarnClassA) {
		t.Fatalf("stored warning: %d %s", code, body)
	}
}
