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
