package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// DecoderRequest is the body of PUT /api/endpoints/{eui}/decoder.
type DecoderRequest struct {
	Decoder    string `json:"decoder"`
	OMSKey     string `json:"omsKey,omitempty"`
	OMSAddress string `json:"omsAddress,omitempty"`
}

// setEndPointDecoder sets the decoder of an end-point, {"decoder": ""} removes it.
func (a *API) setEndPointDecoder(w http.ResponseWriter, r *http.Request) {
	var q DecoderRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		fail(w, 400, err)
		return
	}
	eui := r.PathValue("eui")
	err := a.Node.SetDecoder(eui, store.Decoder{Name: q.Decoder, OMSKey: q.OMSKey, OMSAddress: q.OMSAddress})
	switch {
	case errors.Is(err, store.ErrNotFound):
		fail(w, 404, err)
		return
	case err != nil:
		fail(w, 400, err)
		return
	}
	e, _ := a.Store.EndPoint(eui)
	reply(w, 200, a.view(e))
}

// OMSDecodeRequest is the body of POST /api/oms/decode. With epEui the key and address of
// that end-point are used, unless the request has its own. Format is the uplink format:
// with 131 (0x83, OMS over mioty) the payload starts with the MBAL-CL byte.
type OMSDecodeRequest struct {
	Payload    string `json:"payload"`
	Format     int64  `json:"format,omitempty"`
	EPEui      string `json:"epEui,omitempty"`
	OMSKey     string `json:"omsKey,omitempty"`
	OMSAddress string `json:"omsAddress,omitempty"`
}

// decodeOMS decodes a wireless M-Bus / OMS telegram, to try a key or a payload.
func (a *API) decodeOMS(w http.ResponseWriter, r *http.Request) {
	var q OMSDecodeRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		fail(w, 400, err)
		return
	}
	payload, err := hex.DecodeString(strings.NewReplacer(" ", "", "-", "", ":", "").Replace(q.Payload))
	if err != nil || len(payload) == 0 {
		fail(w, 400, errors.New("payload: want hex"))
		return
	}
	d := store.Decoder{Name: "oms"}
	if q.EPEui != "" {
		stored, err := a.Store.Decoder(q.EPEui)
		if err != nil {
			fail(w, 404, errors.New("end-point has no oms decoder"))
			return
		}
		d = stored
	}
	if q.OMSKey != "" {
		d.OMSKey = q.OMSKey
	}
	if q.OMSAddress != "" {
		d.OMSAddress = q.OMSAddress
	}
	d, err = node.CheckDecoder(d)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if q.Format < 0 || q.Format > 255 {
		fail(w, 400, errors.New("format: want 0 to 255"))
		return
	}
	out, err := node.DecodeOMS(payload, q.Format, d)
	if err != nil {
		reply(w, 422, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	reply(w, 200, out)
}
