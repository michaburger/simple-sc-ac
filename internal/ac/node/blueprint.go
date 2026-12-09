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

// decode decodes a stored uplink and stores the values: with the decoder of the
// end-point (oms), else with its blueprint. Without an engine or without a blueprint
// nothing is decoded. It returns the blueprint, if one was used, and the decoded payload,
// if decoding worked.
func (n *Node) decode(id int64, ep store.EndPoint, format int64, data []byte) (*store.Blueprint, *blueprint.Decoded) {
	if d, err := n.cfg.Store.Decoder(ep.EUI); err == nil {
		return nil, n.decodeOMS(id, ep, d, data)
	}
	if ep.Blueprint == "" {
		return nil, nil
	}
	bp, err := n.cfg.Store.Blueprint(ep.Blueprint)
	if err != nil {
		n.cfg.Log.Warn("blueprint of the end-point not found", "epEui", ep.EUI, "blueprint", ep.Blueprint)
		_ = n.cfg.Store.SetDecoded(id, "", "blueprint "+ep.Blueprint+" not found")
		return nil, nil
	}
	e := n.cfg.Blueprints
	if e == nil {
		return &bp, nil
	}
	d, err := n.decodeWith(e, bp, ep, format, data)
	if err != nil {
		n.cfg.Log.Warn("uplink not decoded", "epEui", ep.EUI, "blueprint", ep.Blueprint, "err", err)
		_ = n.cfg.Store.SetDecoded(id, "", err.Error())
		return &bp, nil
	}
	values, _ := json.Marshal(d.Values)
	_ = n.cfg.Store.SetDecoded(id, string(values), "")
	return &bp, d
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
