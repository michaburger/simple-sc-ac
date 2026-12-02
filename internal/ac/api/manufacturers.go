package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// ManufacturerRequest is the body of POST /api/manufacturers.
type ManufacturerRequest struct {
	Name string `json:"name"`
	PEM  string `json:"pem"`
}

// manufacturerView is one entry as the API shows it.
type manufacturerView struct {
	Name        string    `json:"name"`
	Kind        string    `json:"kind"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	Subject     string    `json:"subject,omitempty"`
	NotAfter    string    `json:"notAfter,omitempty"`
	Created     time.Time `json:"created"`
	Error       string    `json:"error,omitempty"`
}

func viewOf(k store.ManufacturerKey) manufacturerView {
	v := manufacturerView{Name: k.Name, Kind: k.Kind, Created: k.Created}
	e, err := passport.ParseTrustEntry(k.Name, []byte(k.PEM))
	if err != nil {
		v.Error = err.Error()
		return v
	}
	v.Fingerprint = e.Fingerprint
	if e.Cert != nil {
		v.Subject = e.Cert.Subject.String()
		v.NotAfter = e.Cert.NotAfter.UTC().Format(time.RFC3339)
	}
	return v
}

func (a *API) listManufacturers(w http.ResponseWriter, _ *http.Request) {
	keys, err := a.Store.ManufacturerKeys()
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := make([]manufacturerView, 0, len(keys))
	for _, k := range keys {
		out = append(out, viewOf(k))
	}
	reply(w, 200, out)
}

// addManufacturer stores a verification key ("PUBLIC KEY", ECDSA P-256) or a trust
// anchor ("CERTIFICATE") for passport signatures. The body is either JSON
// (ManufacturerRequest) or the PEM file itself, with the name in ?name=.
func (a *API) addManufacturer(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, 400, err)
		return
	}
	var q ManufacturerRequest
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("-----BEGIN")) {
		q = ManufacturerRequest{Name: r.URL.Query().Get("name"), PEM: string(body)}
	} else {
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&q); err != nil {
			fail(w, 400, err)
			return
		}
	}
	e, err := passport.ParseTrustEntry(q.Name, []byte(q.PEM))
	if err != nil {
		fail(w, 400, err)
		return
	}
	k := store.ManufacturerKey{Name: e.Name, Kind: e.Kind, PEM: q.PEM}
	if err := a.Store.AddManufacturerKey(k); err != nil {
		if errors.Is(err, store.ErrExists) {
			fail(w, 409, errors.New("an entry with this name exists, remove it first"))
			return
		}
		fail(w, 500, err)
		return
	}
	keys, _ := a.Store.ManufacturerKeys()
	for _, got := range keys {
		if got.Name == e.Name {
			reply(w, 201, viewOf(got))
			return
		}
	}
	reply(w, 201, viewOf(k))
}

func (a *API) deleteManufacturer(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.DeleteManufacturerKey(r.PathValue("name")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			fail(w, 404, err)
			return
		}
		fail(w, 500, err)
		return
	}
	w.WriteHeader(204)
}
