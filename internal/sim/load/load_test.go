package load

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

func TestGenerate(t *testing.T) {
	devs, err := Generate(3, 0x0200000000200000)
	if err != nil || len(devs) != 3 {
		t.Fatal(err)
	}
	if devs[2].EP.EUI.String() != "02-00-00-00-00-20-00-02" || devs[2].ShAddr != 2 || len(devs[0].Key()) != 32 || devs[0].Key() == devs[1].Key() {
		t.Fatalf("%+v %s %s", devs[2].EP, devs[0].Key(), devs[1].Key())
	}
	if _, err := Generate(0, 1); err == nil {
		t.Fatal("0 end-points generated")
	}
	if _, err := Generate(MaxEndPoints+1, 1); err == nil {
		t.Fatal("more end-points than short addresses")
	}
}

func TestPercentile(t *testing.T) {
	var l []time.Duration
	for i := 1; i <= 100; i++ {
		l = append(l, time.Duration(i))
	}
	if Percentile(l, 50) != 50 || Percentile(l, 95) != 95 || Percentile(l, 100) != 100 || Percentile(l, 0) != 1 || Percentile(nil, 50) != 0 {
		t.Fatal(Percentile(l, 50), Percentile(l, 95))
	}
}

// Register and Remove talk to the REST interface of simple-ac.
func TestRegisterRemove(t *testing.T) {
	var mu sync.Mutex
	got := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/endpoints":
			var q map[string]any
			_ = json.NewDecoder(r.Body).Decode(&q)
			got[q["epEui"].(string)] = q
			w.WriteHeader(201)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/endpoints/"):
			delete(got, strings.TrimPrefix(r.URL.Path, "/api/endpoints/"))
			w.WriteHeader(204)
		default:
			http.Error(w, "no", 400)
		}
	}))
	defer srv.Close()
	devs, _ := Generate(20, idt.EUI64(0x0200000000200000))
	if err := Register(context.Background(), srv.Client(), srv.URL+"/", devs, 4); err != nil {
		t.Fatal(err)
	}
	q := got["02-00-00-00-00-20-00-13"]
	if len(got) != 20 || q["class"] != "z" || q["preAttach"] != true || q["shAddr"] != "0013" || q["nwkKey"] != devs[19].Key() {
		t.Fatalf("%d %v", len(got), q)
	}
	if err := Remove(context.Background(), srv.Client(), srv.URL, devs, 4); err != nil || len(got) != 0 {
		t.Fatalf("%v, %d left", err, len(got))
	}
	if err := Remove(context.Background(), srv.Client(), srv.URL+"/x", devs[:1], 1); err == nil {
		t.Fatal("no error for a refused request")
	}
}
