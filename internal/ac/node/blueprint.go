package node

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
)

// ErrInvalidBlueprint is returned for a blueprint the engine refuses.
var ErrInvalidBlueprint = errors.New("blueprint not valid")

// BlueprintResult is the answer to adding a blueprint.
type BlueprintResult struct {
	TypeEUI string `json:"typeEui"`
	// Validated is false if no blueprint engine is configured: the blueprint is stored
	// but not checked, and payloads are not decoded.
	Validated bool                `json:"validated"`
	Findings  []blueprint.Finding `json:"findings,omitempty"`
	Replaced  bool                `json:"replaced,omitempty"`
}

// AddBlueprint checks a blueprint with the engine, if there is one, and stores it under
// its typeEui. A blueprint with errors is refused with ErrInvalidBlueprint, the result
// then holds the findings.
func (n *Node) AddBlueprint(bp []byte, source string) (BlueprintResult, error) {
	var res BlueprintResult
	eui, err := blueprint.TypeEUI(bp)
	if err != nil {
		return res, err
	}
	res.TypeEUI = eui
	if e := n.cfg.Blueprints; e != nil {
		v, err := e.Validate(bp)
		if err != nil {
			return res, err
		}
		res.Validated, res.Findings = true, v.Findings
		if !v.OK {
			return res, ErrInvalidBlueprint
		}
	}
	if old, err := n.cfg.Store.Blueprint(eui); err == nil {
		res.Replaced = old.JSON != string(bp)
	}
	return res, n.cfg.Store.PutBlueprint(store.Blueprint{TypeEUI: eui, JSON: string(bp), Source: source})
}

// decode decodes a stored uplink and stores the values or the reason decoding failed:
// with the decoder of the end-point (oms), else with its blueprint. An empty payload, an
// end-point without decoder and blueprint, or a blueprint without engine are not decoded
// (tried false). It returns the blueprint, if one was used, and the decoded payload, if
// decoding worked.
func (n *Node) decode(id int64, ep store.EndPoint, format int64, data []byte) (bp *store.Blueprint, dec *blueprint.Decoded, tried bool) {
	if len(data) == 0 {
		return nil, nil, false
	}
	if d, err := n.cfg.Store.Decoder(ep.EUI); err == nil {
		return nil, n.decodeOMS(id, ep, d, format, data), true
	}
	if ep.Blueprint == "" {
		return nil, nil, false
	}
	b, err := n.cfg.Store.Blueprint(ep.Blueprint)
	if err != nil {
		n.cfg.Log.Warn("blueprint of the end-point not found", "epEui", ep.EUI, "blueprint", ep.Blueprint)
		_ = n.cfg.Store.SetDecoded(id, "", "blueprint "+ep.Blueprint+" not found")
		return nil, nil, true
	}
	e := n.cfg.Blueprints
	if e == nil {
		return &b, nil, false
	}
	d, err := n.decodeWith(e, b, ep, format, data)
	if err != nil {
		n.cfg.Log.Warn("uplink not decoded", "epEui", ep.EUI, "blueprint", ep.Blueprint, "err", err)
		_ = n.cfg.Store.SetDecoded(id, "", err.Error())
		return &b, nil, true
	}
	values, _ := json.Marshal(d.Values)
	_ = n.cfg.Store.SetDecoded(id, string(values), "")
	return &b, d, true
}

// RedecodeResult counts what decoding stored uplinks again did.
type RedecodeResult struct {
	EndPoints int `json:"endPoints"`
	Uplinks   int `json:"uplinks"`
	Decoded   int `json:"decoded"`
	Failed    int `json:"failed"`
	// Skipped uplinks were not decoded: empty payload, or nothing to decode with.
	Skipped int `json:"skipped"`
}

// Redecode decodes the stored uplinks of the end-points again, with their current
// decoder or blueprint, and stores the values or the reason decoding failed. Use it after
// a blueprint was replaced. Uplinks with an empty payload get their note and lose a
// decodeError from before.
func (n *Node) Redecode(euis []string) (RedecodeResult, error) {
	res := RedecodeResult{}
	eps := map[string]store.EndPoint{}
	for _, eui := range euis {
		ep, err := n.cfg.Store.EndPoint(eui)
		if err != nil {
			return res, err
		}
		eps[eui] = ep
	}
	res.EndPoints = len(eps)
	var after int64
	for {
		ups, err := n.cfg.Store.UplinksSince(euis, after, 500)
		if err != nil {
			return res, err
		}
		if len(ups) == 0 {
			break
		}
		for _, u := range ups {
			after = u.ID
			res.Uplinks++
			data, err := hex.DecodeString(u.Payload)
			if err != nil {
				res.Skipped++
				continue
			}
			if len(data) == 0 {
				_ = n.cfg.Store.SetDecoded(u.ID, "", "")
				if u.Note == "" {
					_ = n.cfg.Store.SetNote(u.ID, store.NoteEmpty)
				}
				res.Skipped++
				continue
			}
			_, d, tried := n.decode(u.ID, eps[u.EPEui], u.Format, data)
			switch {
			case !tried:
				res.Skipped++
			case d != nil:
				res.Decoded++
			default:
				res.Failed++
			}
		}
	}
	n.cfg.Log.Info("uplinks decoded again", "endPoints", res.EndPoints, "uplinks", res.Uplinks, "decoded", res.Decoded, "failed", res.Failed, "skipped", res.Skipped)
	return res, nil
}

func (n *Node) decodeWith(e *blueprint.Engine, bp store.Blueprint, ep store.EndPoint, format int64, data []byte) (*blueprint.Decoded, error) {
	var calib json.RawMessage
	if len(ep.Passport) > 0 {
		var rec map[string]json.RawMessage
		if json.Unmarshal(ep.Passport, &rec) == nil {
			calib = rec["calib"]
		}
	}
	d, err := e.Decode(json.RawMessage(bp.JSON), "uplink", int(format), data, calib)
	if err != nil {
		return nil, err
	}
	if !d.OK {
		var msgs []string
		for _, f := range d.Findings {
			if f.Severity == "error" {
				msgs = append(msgs, f.ID+": "+f.Message)
			}
		}
		return nil, fmt.Errorf("format %d, payload %s: %s", format, strings.ToUpper(hex.EncodeToString(data)), strings.Join(msgs, "; "))
	}
	return &d, nil
}
