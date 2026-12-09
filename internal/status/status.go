// Package status is the read-only status page of simple-sc-ac. It serves one page that
// shows what the REST interfaces of simple-sc and simple-ac return, behind a login. The page
// passes on GET requests only, so nothing can be changed through it, even when it is
// reachable from the internet. The optional admin pass-through (AdminHandler) passes
// writes too and stays on a private port.
package status

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/rest"
)

//go:embed web
var web embed.FS

// Config of the status page.
type Config struct {
	Username string
	Password string
	SCURL    string // REST interface of simple-sc, empty: not shown
	ACURL    string // REST interface of simple-ac, empty: not shown
	Version  string
	Log      *slog.Logger
	// FailDelay slows down wrong logins, default one second.
	FailDelay time.Duration
}

// Handler returns the HTTP handler of the status page.
func Handler(c Config) http.Handler {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if c.FailDelay == 0 {
		c.FailDelay = time.Second
	}
	static, _ := fs.Sub(web, "web")
	client := &http.Client{Timeout: 10 * time.Second}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	m.HandleFunc("GET /config.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", rest.ContentType)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": c.Version, "sc": c.SCURL != "", "ac": c.ACURL != ""})
	})
	for prefix, upstream := range map[string]string{"sc": c.SCURL, "ac": c.ACURL} {
		if upstream == "" {
			continue
		}
		m.Handle("/"+prefix+"/api/", proxy(client, "/"+prefix, upstream, false, c.Log))
	}
	files := http.FileServerFS(static)
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		files.ServeHTTP(w, r)
	})
	return secure(auth(c, m))
}

// AdminHandler passes every request below /sc/api/ and /ac/api/ on to the REST interfaces,
// writes included, behind the same login. It serves no page. Do not make it public: it
// is meant for a tunnel or your own network, where the REST interfaces themselves are
// not reachable.
func AdminHandler(c Config) http.Handler {
	if c.Log == nil {
		c.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if c.FailDelay == 0 {
		c.FailDelay = time.Second
	}
	client := &http.Client{Timeout: 30 * time.Second}
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	for prefix, upstream := range map[string]string{"sc": c.SCURL, "ac": c.ACURL} {
		if upstream != "" {
			m.Handle("/"+prefix+"/api/", proxy(client, "/"+prefix, upstream, true, c.Log))
		}
	}
	return secure(auth(c, m))
}

// proxy passes requests below prefix on to upstream: GET only, or every method when
// write is true.
func proxy(client *http.Client, prefix, upstream string, write bool, log *slog.Logger) http.Handler {
	base, err := url.Parse(strings.TrimRight(upstream, "/"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && !write {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			http.Error(w, "bad upstream address", http.StatusBadGateway)
			return
		}
		p := path.Clean(strings.TrimPrefix(r.URL.Path, prefix))
		if !strings.HasPrefix(p, "/api/") {
			http.NotFound(w, r)
			return
		}
		u := *base
		u.Path = base.Path + p
		u.RawQuery = r.URL.RawQuery
		var body io.Reader
		if r.Method != http.MethodGet {
			body = io.LimitReader(r.Body, 16<<20)
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		resp, err := client.Do(req)
		if err != nil {
			log.Debug("upstream not reachable", "upstream", base.Host, "err", err)
			w.Header().Set("Content-Type", rest.ContentType)
			w.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "not reachable"})
			return
		}
		defer resp.Body.Close()
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 16<<20))
	})
}

// auth asks for the user name and password, except for the health check.
func auth(c Config, next http.Handler) http.Handler {
	wantUser := sha256.Sum256([]byte(c.Username))
	wantPass := sha256.Sum256([]byte(c.Password))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		user, pass, ok := r.BasicAuth()
		u, p := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(pass))
		if ok && c.Password != "" && subtle.ConstantTimeCompare(u[:], wantUser[:])&subtle.ConstantTimeCompare(p[:], wantPass[:]) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		if ok {
			c.Log.Warn("wrong login on the status page", "remote", r.RemoteAddr)
			time.Sleep(c.FailDelay)
		}
		w.Header().Set("WWW-Authenticate", `Basic realm="simple-sc-ac status", charset="UTF-8"`)
		http.Error(w, "login required", http.StatusUnauthorized)
	})
}

func secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// Password returns the configured password, or the one kept in dir, or makes a new one
// and keeps it there. created is true for a new password.
func Password(configured, dir string) (pw string, created bool, err error) {
	if configured != "" {
		return configured, false, nil
	}
	file := filepath.Join(dir, "password")
	if b, err := os.ReadFile(file); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), false, nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", false, err
	}
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return "", false, err
	}
	pw = hex.EncodeToString(raw)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", false, err
	}
	if err := os.WriteFile(file, []byte(pw+"\n"), 0o600); err != nil {
		return "", false, err
	}
	return pw, true, nil
}
