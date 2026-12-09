package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/rest"
)

type blueprintView struct {
	TypeEUI string    `json:"typeEui"`
	Name    string    `json:"name,omitempty"`
	Vendor  string    `json:"vendor,omitempty"`
	Source  string    `json:"source"`
	Created time.Time `json:"created"`
}

func viewBlueprint(b store.Blueprint) blueprintView {
	var head struct {
		Meta struct {
			Name   string `json:"name"`
			Vendor string `json:"vendor"`
		} `json:"meta"`
	}
	_ = json.Unmarshal([]byte(b.JSON), &head)
	return blueprintView{TypeEUI: b.TypeEUI, Name: head.Meta.Name, Vendor: head.Meta.Vendor, Source: b.Source, Created: b.Created}
}

func (a *API) listBlueprints(w http.ResponseWriter, _ *http.Request) {
	l, err := a.Store.Blueprints()
	if err != nil {
		fail(w, 500, err)
		return
	}
	out := make([]blueprintView, 0, len(l))
	for _, b := range l {
		out = append(out, viewBlueprint(b))
	}
	reply(w, 200, out)
}

func (a *API) getBlueprint(w http.ResponseWriter, r *http.Request) {
	b, err := a.Store.Blueprint(strings.ToUpper(r.PathValue("typeEui")))
	if err != nil {
		fail(w, 404, err)
		return
	}
	w.Header().Set("Content-Type", rest.ContentType)
	_, _ = io.WriteString(w, b.JSON)
}

// addBlueprint checks and stores a blueprint. A blueprint with errors is refused with
// 422 and the findings.
func (a *API) addBlueprint(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		fail(w, 400, err)
		return
	}
	res, err := a.Node.AddBlueprint(body, "manual")
	switch {
	case errors.Is(err, node.ErrInvalidBlueprint):
		reply(w, 422, map[string]any{"error": err.Error(), "typeEui": res.TypeEUI, "findings": res.Findings})
	case err != nil:
		fail(w, 400, err)
	default:
		reply(w, 201, res)
	}
}

func (a *API) deleteBlueprint(w http.ResponseWriter, r *http.Request) {
	if err := a.Store.DeleteBlueprint(strings.ToUpper(r.PathValue("typeEui"))); err != nil {
		fail(w, 404, err)
		return
	}
	w.WriteHeader(204)
}

// DecodeRequest is the body of POST /api/blueprints/{typeEui}/decode.
type DecodeRequest struct {
	Direction string          `json:"direction,omitempty"` // uplink (default) or downlink
	Format    int             `json:"format"`
	Payload   string          `json:"payload"` // hex
	Calib     json.RawMessage `json:"calib,omitempty"`
}

// decodeBlueprint decodes a payload with a stored blueprint, to try a blueprint out.
func (a *API) decodeBlueprint(w http.ResponseWriter, r *http.Request) {
	e := a.Node.Blueprints()
	if e == nil {
		fail(w, 501, errors.New("no blueprint engine configured, see [blueprint] engine"))
		return
	}
	var q DecodeRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		fail(w, 400, err)
		return
	}
	if q.Direction == "" {
		q.Direction = "uplink"
	}
	if q.Direction != "uplink" && q.Direction != "downlink" {
		fail(w, 400, fmt.Errorf("direction %q: want uplink or downlink", q.Direction))
		return
	}
	payload, err := hex.DecodeString(strings.ReplaceAll(q.Payload, " ", ""))
	if err != nil {
		fail(w, 400, fmt.Errorf("payload: %w", err))
		return
	}
	b, err := a.Store.Blueprint(strings.ToUpper(r.PathValue("typeEui")))
	if err != nil {
		fail(w, 404, err)
		return
	}
	d, err := e.Decode(json.RawMessage(b.JSON), q.Direction, q.Format, payload, q.Calib)
	if err != nil {
		fail(w, 422, err)
		return
	}
	reply(w, 200, d)
}

// setEndPointBlueprint sets the blueprint of an end-point: {"blueprint": "<typeEui>"},
// empty to stop decoding.
func (a *API) setEndPointBlueprint(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Blueprint string `json:"blueprint"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		fail(w, 400, err)
		return
	}
	q.Blueprint = strings.ToUpper(q.Blueprint)
	if q.Blueprint != "" {
		if _, err := a.Store.Blueprint(q.Blueprint); err != nil {
			fail(w, 400, fmt.Errorf("blueprint %s: add it first: %w", q.Blueprint, err))
			return
		}
	}
	eui := r.PathValue("eui")
	if err := a.Store.SetEndPointBlueprint(eui, q.Blueprint); err != nil {
		fail(w, 404, err)
		return
	}
	e, _ := a.Store.EndPoint(eui)
	reply(w, 200, a.view(e))
}

// redecodeBlueprint decodes the stored uplinks of all end-points with this blueprint
// again, e.g. after the blueprint was replaced.
func (a *API) redecodeBlueprint(w http.ResponseWriter, r *http.Request) {
	if a.Node.Blueprints() == nil {
		fail(w, 501, errors.New("no blueprint engine configured, see [blueprint] engine"))
		return
	}
	typeEUI := strings.ToUpper(r.PathValue("typeEui"))
	if _, err := a.Store.Blueprint(typeEUI); err != nil {
		fail(w, 404, err)
		return
	}
	eps, err := a.Store.EndPointsWithBlueprint(typeEUI)
	if err != nil {
		fail(w, 500, err)
		return
	}
	res, err := a.Node.Redecode(eps)
	if err != nil {
		fail(w, 500, err)
		return
	}
	reply(w, 200, res)
}

// redecodeEndPoint decodes the stored uplinks of one end-point again.
func (a *API) redecodeEndPoint(w http.ResponseWriter, r *http.Request) {
	res, err := a.Node.Redecode([]string{r.PathValue("eui")})
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, err)
	case err != nil:
		fail(w, 500, err)
	default:
		reply(w, 200, res)
	}
}
