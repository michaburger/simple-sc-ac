package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/rest"
)

// maxPassportFile is the largest passport file the API takes.
const maxPassportFile = 32 << 20

// importPassport reads a passport file from the body, stores the accepted end-points and
// answers with the report. ?name= is kept with the import, e.g. the file name.
func (a *API) importPassport(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxPassportFile+1))
	if err != nil {
		fail(w, 400, err)
		return
	}
	if len(body) > maxPassportFile {
		fail(w, 413, fmt.Errorf("passport file larger than %d MiB", maxPassportFile>>20))
		return
	}
	rep, err := a.Node.ImportPassport(r.Context(), r.URL.Query().Get("name"), body)
	if err != nil {
		fail(w, 500, err)
		return
	}
	reply(w, 200, rep)
}

type importView struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name,omitempty"`
	Created  time.Time `json:"created"`
	Accepted int       `json:"accepted"`
	Rejected int       `json:"rejected"`
}

func (a *API) listImports(w http.ResponseWriter, _ *http.Request) {
	l, err := a.Store.PassportImports(100)
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := make([]importView, 0, len(l))
	for _, p := range l {
		out = append(out, importView{ID: p.ID, Name: p.Name, Created: p.Created, Accepted: p.Accepted, Rejected: p.Rejected})
	}
	reply(w, 200, out)
}

func (a *API) getImport(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, errors.New("want a number"))
		return
	}
	p, err := a.Store.PassportImportByID(id)
	if err != nil {
		fail(w, 404, err)
		return
	}
	var rep map[string]any
	if err := json.Unmarshal(p.Report, &rep); err != nil || rep == nil {
		fail(w, 500, fmt.Errorf("stored report: %v", err))
		return
	}
	rep["id"] = p.ID
	reply(w, 200, rep)
}

// PassportKeyRequest is the body of POST /api/passportkeys. Without key, an RSA key pair
// is generated (alg RSA-OAEP-256 only). With key: a PEM PRIVATE KEY for RSA-OAEP-256 or
// 64 hex digits for A256KW.
type PassportKeyRequest struct {
	KID string `json:"kid"`
	Alg string `json:"alg"`
	Key string `json:"key,omitempty"`
}

type passportKeyView struct {
	KID         string    `json:"kid"`
	Alg         string    `json:"alg"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	PublicKey   string    `json:"publicKey,omitempty"`
	Created     time.Time `json:"created"`
	Error       string    `json:"error,omitempty"`
}

func keyView(k store.PassportKey, withPublic bool) passportKeyView {
	v := passportKeyView{KID: k.KID, Alg: k.Alg, Created: k.Created}
	dk, err := passport.ParseDecryptionKey(k.KID, k.Alg, k.Material)
	if err != nil {
		v.Error = err.Error()
		return v
	}
	v.Fingerprint = dk.Fingerprint()
	if withPublic && dk.RSA != nil {
		pub, _ := dk.PublicPEM()
		v.PublicKey = string(pub)
	}
	return v
}

func (a *API) listPassportKeys(w http.ResponseWriter, _ *http.Request) {
	keys, err := a.Store.PassportKeys()
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := make([]passportKeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, keyView(k, false))
	}
	reply(w, 200, out)
}

// addPassportKey generates or imports a key-encryption key. The private part never
// leaves the AC again.
func (a *API) addPassportKey(w http.ResponseWriter, r *http.Request) {
	var q PassportKeyRequest
	if err := rest.Decode(io.LimitReader(r.Body, 1<<20), &q); err != nil {
		fail(w, 400, err)
		return
	}
	if q.Alg == "" {
		q.Alg = passport.AlgRSA
	}
	var dk passport.DecryptionKey
	var err error
	switch {
	case q.Key == "" && q.Alg == passport.AlgRSA:
		if q.KID == "" {
			fail(w, 400, errors.New("kid is required"))
			return
		}
		dk, err = passport.NewRSAKey(q.KID)
	case q.Key == "":
		err = errors.New("an A256KW key is agreed with the manufacturer: give it as key, 64 hex digits")
	default:
		dk, err = passport.ParseDecryptionKey(q.KID, q.Alg, q.Key)
	}
	if err != nil {
		fail(w, 400, err)
		return
	}
	material, err := dk.Material()
	if err != nil {
		fail(w, 500, err)
		return
	}
	k := store.PassportKey{KID: dk.KID, Alg: dk.Alg, Material: material}
	if err := a.Store.AddPassportKey(k); err != nil {
		code := 500
		if errors.Is(err, store.ErrExists) {
			code, err = 409, fmt.Errorf("kid %q exists already, remove it first", q.KID)
		}
		fail(w, code, err)
		return
	}
	k.Created = time.Now().UTC()
	reply(w, 201, keyView(k, true))
}

// publicPassportKey returns the RSA public key as PEM, for the manufacturer.
func (a *API) publicPassportKey(w http.ResponseWriter, r *http.Request) {
	kid := r.PathValue("kid")
	for _, dk := range a.Node.DecryptionKeys() {
		if dk.KID != kid {
			continue
		}
		pub, err := dk.PublicPEM()
		if err != nil {
			fail(w, 400, err)
			return
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		_, _ = w.Write(pub)
		return
	}
	fail(w, 404, store.ErrNotFound)
}

func (a *API) deletePassportKey(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.DeletePassportKey(r.PathValue("kid")); err != nil {
		fail(w, 404, err)
		return
	}
	w.WriteHeader(204)
}
