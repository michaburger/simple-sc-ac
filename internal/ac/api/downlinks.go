package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/scclient"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// queueDownlink takes a downlink for an end-point. "data" is a short form for one payload.
func (a *API) queueDownlink(w http.ResponseWriter, r *http.Request) {
	var q struct {
		store.DownlinkRequest
		Data string `json:"data"`
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		fail(w, 400, err)
		return
	}
	req := q.DownlinkRequest
	if q.Data != "" {
		req.UserData = append([]string{q.Data}, req.UserData...)
	}
	d, err := a.Node.QueueDownlink(r.Context(), r.PathValue("eui"), req)
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, err)
	case errors.Is(err, node.ErrDownlinkTooLarge):
		fail(w, 400, err)
	case errors.Is(err, node.ErrInvalidDownlink):
		fail(w, 422, err)
	case errors.Is(err, node.ErrNoServiceCenter), errors.Is(err, scclient.ErrNotConnected):
		fail(w, 409, err)
	case err != nil:
		fail(w, 500, err)
	case d.State == "failed":
		reply(w, 502, d) // stored, but the Service Center refused it
	default:
		reply(w, 201, d)
	}
}

func (a *API) listDownlinks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 50
	}
	ep := r.URL.Query().Get("ep")
	if v := r.PathValue("eui"); v != "" {
		ep = v
	}
	l, err := a.Store.Downlinks(ep, r.URL.Query().Get("state"), limit)
	if err != nil {
		fail(w, 500, err)
		return
	}
	reply(w, 200, l)
}

func (a *API) revokeDownlink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, err)
		return
	}
	err = a.Node.RevokeDownlink(r.Context(), r.PathValue("eui"), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, err)
	case errors.Is(err, node.ErrInvalidDownlink):
		fail(w, 409, err)
	case errors.Is(err, node.ErrNoServiceCenter), errors.Is(err, scclient.ErrNotConnected):
		fail(w, 409, err)
	case err != nil:
		fail(w, 502, err)
	default:
		d, _ := a.Store.Downlink(id)
		reply(w, 200, d)
	}
}

func (a *API) dlReports(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 50
	}
	l, err := a.Store.DLReports(r.PathValue("eui"), limit)
	if err != nil {
		fail(w, 500, err)
		return
	}
	reply(w, 200, l)
}
