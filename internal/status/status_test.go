package status

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newPage(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var seen []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"program":"simple-sc"}`)
	}))
	t.Cleanup(up.Close)
	page := httptest.NewServer(Handler(Config{Username: "admin", Password: "secret", SCURL: up.URL, FailDelay: time.Millisecond}))
	t.Cleanup(page.Close)
	return page, &seen
}

func do(t *testing.T, method, url string, login bool) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader("{}"))
	if login {
		req.SetBasicAuth("admin", "secret")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestLoginRequired(t *testing.T) {
	page, _ := newPage(t)
	for _, p := range []string{"/", "/app.js", "/sc/api/status", "/config.json"} {
		if resp, _ := do(t, "GET", page.URL+p, false); resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatalf("%s without login: %d", p, resp.StatusCode)
		}
	}
	req, _ := http.NewRequest("GET", page.URL+"/", nil)
	req.SetBasicAuth("admin", "wrong")
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != 401 {
		t.Fatalf("wrong password: %d", resp.StatusCode)
	}
	if resp, body := do(t, "GET", page.URL+"/healthz", false); resp.StatusCode != 200 || body != "ok\n" {
		t.Fatalf("healthz: %d %q", resp.StatusCode, body)
	}
}

func TestPageAndProxy(t *testing.T) {
	page, seen := newPage(t)
	resp, body := do(t, "GET", page.URL+"/", true)
	if resp.StatusCode != 200 || !strings.Contains(body, "simple-sc-ac status") {
		t.Fatalf("page: %d", resp.StatusCode)
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatal("no CSP")
	}
	resp, body = do(t, "GET", page.URL+"/sc/api/uplinks?limit=5", true)
	if resp.StatusCode != 200 || !strings.Contains(body, "simple-sc") {
		t.Fatalf("proxy: %d %s", resp.StatusCode, body)
	}
	if got := (*seen)[len(*seen)-1]; got != "GET /api/uplinks?limit=5" {
		t.Fatalf("upstream saw %q", got)
	}
	_, body = do(t, "GET", page.URL+"/config.json", true)
	if !strings.Contains(body, `"sc":true`) || !strings.Contains(body, `"ac":false`) {
		t.Fatalf("config: %s", body)
	}
	if resp, _ := do(t, "GET", page.URL+"/ac/api/status", true); resp.StatusCode == 200 {
		t.Fatal("AC not configured but answered")
	}
}

func TestReadOnly(t *testing.T) {
	page, seen := newPage(t)
	n := len(*seen)
	for _, m := range []string{"POST", "DELETE", "PUT", "PATCH"} {
		if resp, _ := do(t, m, page.URL+"/sc/api/basestations/02-00-00-00-00-00-0B-01/accept", true); resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s passed: %d", m, resp.StatusCode)
		}
	}
	if resp, _ := do(t, "GET", page.URL+"/sc/other", true); resp.StatusCode != 404 {
		t.Fatalf("path outside /api: %d", resp.StatusCode)
	}
	if len(*seen) != n {
		t.Fatalf("upstream reached: %v", (*seen)[n:])
	}
}

func TestPassword(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "status")
	if pw, created, _ := Password("mine", dir); pw != "mine" || created {
		t.Fatal("configured password not used")
	}
	pw, created, err := Password("", dir)
	if err != nil || !created || len(pw) < 16 {
		t.Fatalf("new password: %q %v %v", pw, created, err)
	}
	again, created, _ := Password("", dir)
	if again != pw || created {
		t.Fatal("password not kept")
	}
	if fi, _ := os.Stat(filepath.Join(dir, "password")); fi == nil {
		t.Fatal("no file")
	}
}

func TestAdminPassesWrites(t *testing.T) {
	var got []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(b))
		w.WriteHeader(201)
	}))
	defer up.Close()
	adm := httptest.NewServer(AdminHandler(Config{Username: "admin", Password: "secret", SCURL: up.URL, FailDelay: time.Millisecond}))
	defer adm.Close()
	if resp, _ := do(t, "POST", adm.URL+"/sc/api/basestations/x/accept", false); resp.StatusCode != 401 {
		t.Fatalf("admin without login: %d", resp.StatusCode)
	}
	if resp, _ := do(t, "POST", adm.URL+"/sc/api/basestations/x/accept", true); resp.StatusCode != 201 {
		t.Fatalf("admin POST: %d", resp.StatusCode)
	}
	if len(got) != 1 || got[0] != "POST /api/basestations/x/accept {}" {
		t.Fatalf("upstream saw %v", got)
	}
	if resp, _ := do(t, "GET", adm.URL+"/", true); resp.StatusCode != 404 {
		t.Fatalf("admin serves a page: %d", resp.StatusCode)
	}
}
