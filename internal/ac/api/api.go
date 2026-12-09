// Package api is the local REST interface of simple-ac, on 127.0.0.1:8108 by default. It
// has no authentication, keep it on your own computer or a private network.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/scclient"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/buildinfo"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/rest"
)

// API serves the endpoints.
type API struct {
	Node  *node.Node
	Store *store.Store
	ACEui idt.EUI64
}

// EndPointRequest is the body of POST /api/endpoints.
type EndPointRequest struct {
	EUI       string `json:"epEui"`
	NwkKey    string `json:"nwkKey"`
	Name      string `json:"name,omitempty"`
	Class     string `json:"class,omitempty"`
	ShAddr    string `json:"shAddr,omitempty"`
	PreAttach bool   `json:"preAttach,omitempty"`
	AttachCnt int64  `json:"attachCnt,omitempty"`
	PacketCnt int64  `json:"packetCnt,omitempty"`
	// Blueprint is the typeEui of a stored blueprint for the payloads.
	Blueprint string `json:"blueprint,omitempty"`
	// Decoder oms decodes the payloads as wireless M-Bus / OMS telegrams, with OMSKey
	// and OMSAddress. Without Decoder the decoder stored before stays.
	Decoder    string `json:"decoder,omitempty"`
	OMSKey     string `json:"omsKey,omitempty"`
	OMSAddress string `json:"omsAddress,omitempty"`
}

// Handler returns the HTTP handler.
func (a *API) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/status", a.status)
	m.HandleFunc("GET /api/servicecenters", a.listSC)
	m.HandleFunc("POST /api/servicecenters", a.addSC)
	m.HandleFunc("POST /api/servicecenters/{name}/request", a.requestSC)
	m.HandleFunc("GET /api/servicecenters/{name}/status", a.scStatus)
	m.HandleFunc("DELETE /api/servicecenters/{name}", a.removeSC)
	m.HandleFunc("GET /api/endpoints", a.listEP)
	m.HandleFunc("POST /api/endpoints", a.putEP)
	m.HandleFunc("GET /api/endpoints/{eui}", a.getEP)
	m.HandleFunc("DELETE /api/endpoints/{eui}", a.deleteEP)
	m.HandleFunc("GET /api/uplinks", a.uplinks)
	m.HandleFunc("GET /api/downlinks", a.listDownlinks)
	m.HandleFunc("GET /api/endpoints/{eui}/downlinks", a.listDownlinks)
	m.HandleFunc("POST /api/endpoints/{eui}/downlinks", a.queueDownlink)
	m.HandleFunc("DELETE /api/endpoints/{eui}/downlinks/{id}", a.revokeDownlink)
	m.HandleFunc("GET /api/endpoints/{eui}/dlreports", a.dlReports)
	m.HandleFunc("GET /api/manufacturers", a.listManufacturers)
	m.HandleFunc("POST /api/manufacturers", a.addManufacturer)
	m.HandleFunc("DELETE /api/manufacturers/{name}", a.deleteManufacturer)
	m.HandleFunc("POST /api/passports", a.importPassport)
	m.HandleFunc("GET /api/passports", a.listImports)
	m.HandleFunc("GET /api/passports/{id}", a.getImport)
	m.HandleFunc("GET /api/passportkeys", a.listPassportKeys)
	m.HandleFunc("POST /api/passportkeys", a.addPassportKey)
	m.HandleFunc("GET /api/passportkeys/{kid}/public", a.publicPassportKey)
	m.HandleFunc("DELETE /api/passportkeys/{kid}", a.deletePassportKey)
	m.HandleFunc("GET /api/blueprints", a.listBlueprints)
	m.HandleFunc("POST /api/blueprints", a.addBlueprint)
	m.HandleFunc("GET /api/blueprints/{typeEui}", a.getBlueprint)
	m.HandleFunc("DELETE /api/blueprints/{typeEui}", a.deleteBlueprint)
	m.HandleFunc("POST /api/blueprints/{typeEui}/decode", a.decodeBlueprint)
	m.HandleFunc("POST /api/blueprints/{typeEui}/redecode", a.redecodeBlueprint)
	m.HandleFunc("POST /api/endpoints/{eui}/redecode", a.redecodeEndPoint)
	m.HandleFunc("PUT /api/endpoints/{eui}/blueprint", a.setEndPointBlueprint)
	m.HandleFunc("PUT /api/endpoints/{eui}/decoder", a.setEndPointDecoder)
	m.HandleFunc("POST /api/oms/decode", a.decodeOMS)
	return m
}

func reply(w http.ResponseWriter, code int, v any) { rest.Reply(w, code, v) }

func fail(w http.ResponseWriter, code int, err error) { rest.Fail(w, code, err) }

// failStore answers 404 for an entry that does not exist, 500 for any other error.
func failStore(w http.ResponseWriter, err error) {
	code := 500
	if errors.Is(err, store.ErrNotFound) {
		code = 404
	}
	fail(w, code, err)
}

func (a *API) infos() []scclient.Info {
	var out []scclient.Info
	for _, c := range a.Node.Clients() {
		out = append(out, c.Info())
	}
	return out
}

func (a *API) status(w http.ResponseWriter, _ *http.Request) {
	eps, _ := a.Store.EndPoints()
	reply(w, 200, map[string]any{"program": "simple-ac", "version": buildinfo.Version, "acEui": a.ACEui.String(),
		"serviceCenters": a.infos(), "endPoints": len(eps)})
}

func (a *API) listSC(w http.ResponseWriter, _ *http.Request) { reply(w, 200, a.infos()) }

func (a *API) scStatus(w http.ResponseWriter, r *http.Request) {
	c, ok := a.Node.Client(r.PathValue("name"))
	if !ok {
		fail(w, 404, errors.New("no such Service Center"))
		return
	}
	st, err := c.Status(r.Context())
	if err != nil {
		fail(w, 502, err)
		return
	}
	if bss, ok := st["baseStations"].([]any); ok {
		for _, b := range bss {
			if m, ok := b.(map[string]any); ok {
				if u, ok := m["bsEui"].(uint64); ok {
					m["bsEui"] = idt.EUI64(u).String()
				}
			}
		}
	}
	reply(w, 200, st)
}

type epView struct {
	store.EndPoint
	State         *store.State         `json:"state,omitempty"`
	Registrations []store.Registration `json:"registrations"`
	// Decoder is set for an end-point with a decoder other than a blueprint. The key
	// is never shown, OMSKeySet tells whether there is one.
	Decoder    string `json:"decoder,omitempty"`
	OMSAddress string `json:"omsAddress,omitempty"`
	OMSKeySet  bool   `json:"omsKeySet,omitempty"`
	// Passport is the passport record of an imported end-point, without keys. Only for
	// GET /api/endpoints/{eui}.
	Passport json.RawMessage `json:"passport,omitempty"`
}

func (a *API) view(e store.EndPoint) epView {
	v := epView{EndPoint: e}
	if d, err := a.Store.Decoder(e.EUI); err == nil {
		v.Decoder, v.OMSAddress, v.OMSKeySet = d.Name, d.OMSAddress, d.KeySet()
	}
	if st, err := a.Store.StateOf(e.EUI); err == nil {
		v.State = &st
	}
	v.Registrations, _ = a.Store.Registrations(e.EUI)
	return v
}

func (a *API) listEP(w http.ResponseWriter, _ *http.Request) {
	eps, err := a.Store.EndPoints()
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := make([]epView, 0, len(eps))
	for _, e := range eps {
		out = append(out, a.view(e))
	}
	reply(w, 200, out)
}

func (a *API) getEP(w http.ResponseWriter, r *http.Request) {
	e, err := a.Store.EndPoint(r.PathValue("eui"))
	if err != nil {
		failStore(w, err)
		return
	}
	v := a.view(e)
	v.Passport = e.Passport
	reply(w, 200, v)
}

func (a *API) putEP(w http.ResponseWriter, r *http.Request) {
	var q EndPointRequest
	if err := rest.Decode(io.LimitReader(r.Body, 1<<16), &q); err != nil {
		fail(w, 400, err)
		return
	}
	if q.Class == "" {
		q.Class = "a"
	}
	e := store.EndPoint{EUI: q.EUI, NwkKey: q.NwkKey, Name: q.Name, Class: q.Class, PreAttach: q.PreAttach, AttachCnt: q.AttachCnt, PacketCnt: q.PacketCnt,
		Blueprint: strings.ToUpper(q.Blueprint)}
	if e.Blueprint != "" {
		if _, err := a.Store.Blueprint(e.Blueprint); err != nil {
			fail(w, 400, fmt.Errorf("blueprint %s: add it first: %w", e.Blueprint, err))
			return
		}
	}
	decoder, err := node.CheckDecoder(store.Decoder{Name: q.Decoder, OMSKey: q.OMSKey, OMSAddress: q.OMSAddress})
	if err != nil {
		fail(w, 400, err)
		return
	}
	if q.Decoder == "" && (q.OMSKey != "" || q.OMSAddress != "") {
		fail(w, 400, errors.New(`omsKey and omsAddress need "decoder": "oms"`))
		return
	}
	if q.ShAddr != "" {
		sh, err := idt.ParseShortAddr(q.ShAddr)
		if err != nil {
			fail(w, 400, err)
			return
		}
		v := idt.ShortAddr(sh)
		e.ShAddr = &v
	}
	if _, err := a.Node.AddEndPoint(r.Context(), e); err != nil {
		fail(w, 400, err)
		return
	}
	if decoder.Name != "" {
		if err := a.Node.SetDecoder(e.EUI, decoder); err != nil {
			fail(w, 400, err)
			return
		}
	}
	got, _ := a.Store.EndPoint(e.EUI)
	reply(w, 201, a.view(got))
}

func (a *API) deleteEP(w http.ResponseWriter, r *http.Request) {
	if err := a.Node.RemoveEndPoint(r.Context(), r.PathValue("eui")); err != nil {
		failStore(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *API) uplinks(w http.ResponseWriter, r *http.Request) {
	limit := rest.Limit(r)
	l, err := a.Store.Uplinks(r.URL.Query().Get("ep"), limit)
	if err != nil {
		fail(w, 500, err)
		return
	}
	reply(w, 200, l)
}

// removeSC disconnects from a Service Center and moves its folder aside.
func (a *API) removeSC(w http.ResponseWriter, r *http.Request) {
	err := a.Node.RemoveServiceCenter(r.PathValue("name"))
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, err)
	case err != nil:
		fail(w, 500, err)
	default:
		w.WriteHeader(204)
	}
}

// requestSC creates the key and the certificate request for a Service Center.
func (a *API) requestSC(w http.ResponseWriter, r *http.Request) {
	csr, err := a.Node.RequestFor(r.PathValue("name"))
	if err != nil {
		fail(w, 400, err)
		return
	}
	reply(w, 201, map[string]string{"acEui": a.ACEui.String(), "csr": string(csr)})
}

// addSC imports a bundle and connects.
func (a *API) addSC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		fail(w, 400, err)
		return
	}
	b, err := a.Node.AddServiceCenter(body)
	if err != nil {
		fail(w, 400, err)
		return
	}
	c, _ := a.Node.Client(b.Name)
	reply(w, 201, c.Info())
}
