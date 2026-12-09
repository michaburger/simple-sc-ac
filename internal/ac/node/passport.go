package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

// ImportReport is the result of one passport import.
type ImportReport struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name,omitempty"`
	Created  time.Time `json:"created"`
	Version  string    `json:"version,omitempty"`
	Accepted int       `json:"accepted"`
	Rejected int       `json:"rejected"`
	// Problems and Warnings of the file as a whole. A problem rejects every end-point.
	Problems  []string         `json:"problems,omitempty"`
	Warnings  []string         `json:"warnings,omitempty"`
	EndPoints []ImportedRecord `json:"endPoints"`
}

// ImportedRecord is the result for one end-point of a passport file.
type ImportedRecord struct {
	// Position in the file: "passports/3" for a signed file, "epTypes/0/epInfo/2" for a
	// cleartext document.
	Position      string               `json:"position"`
	EpEUI         string               `json:"epEui,omitempty"`
	Result        string               `json:"result"` // accepted or rejected
	Signer        string               `json:"signer,omitempty"`
	IAT           *time.Time           `json:"iat,omitempty"`
	Problems      []string             `json:"problems,omitempty"`
	Warnings      []string             `json:"warnings,omitempty"`
	Registrations []store.Registration `json:"registrations,omitempty"`
}

// trust builds the passport trust entries from the stored manufacturer keys. A broken
// entry is logged and left out.
func (n *Node) trust() *passport.Trust {
	t := &passport.Trust{}
	keys, err := n.cfg.Store.ManufacturerKeys()
	if err != nil {
		n.cfg.Log.Error("manufacturer keys", "err", err)
	}
	for _, k := range keys {
		if err := t.Add(k.Name, []byte(k.PEM)); err != nil {
			n.cfg.Log.Warn("manufacturer key not usable", "name", k.Name, "err", err)
		}
	}
	return t
}

// DecryptionKeys returns the AC's key-encryption keys. A broken entry is logged and left
// out.
func (n *Node) DecryptionKeys() []passport.DecryptionKey {
	stored, err := n.cfg.Store.PassportKeys()
	if err != nil {
		n.cfg.Log.Error("passport keys", "err", err)
	}
	var out []passport.DecryptionKey
	for _, k := range stored {
		dk, err := passport.ParseDecryptionKey(k.KID, k.Alg, k.Material)
		if err != nil {
			n.cfg.Log.Warn("passport key not usable", "kid", k.KID, "err", err)
			continue
		}
		out = append(out, dk)
	}
	return out
}

// ImportPassport reads a passport file, stores every accepted end-point and registers it
// at every connected Service Center. The report gives the reason for every rejected
// end-point and is stored. The error is only for failures of the AC itself.
func (n *Node) ImportPassport(ctx context.Context, name string, data []byte) (ImportReport, error) {
	if n.cfg.Passports == nil {
		return ImportReport{}, errors.New("no passport schema loaded")
	}
	n.importMu.Lock()
	defer n.importMu.Unlock()

	opt := passport.Options{
		AllowPlaintextKeys: n.cfg.AllowPlaintextKeys,
		AllowUnsigned:      n.cfg.AllowUnsigned,
		Keys:               n.DecryptionKeys(),
		LastIAT: func(eui string) (time.Time, bool) {
			t, ok, err := n.cfg.Store.PassportIAT(eui)
			return t, ok && err == nil
		},
	}
	doc := n.cfg.Passports.ReadFile(data, n.trust(), opt)
	rep := ImportReport{Name: name, Version: doc.Version, EndPoints: []ImportedRecord{}}
	for _, f := range doc.Findings {
		if f.Warning {
			rep.Warnings = append(rep.Warnings, f.String())
		} else {
			rep.Problems = append(rep.Problems, f.String())
		}
	}

	for _, rec := range doc.Records {
		ir := ImportedRecord{EpEUI: rec.EpEUI, Result: "rejected", Signer: rec.Signer}
		if rec.Passport >= 0 {
			ir.Position = fmt.Sprintf("passports/%d", rec.Passport)
		} else {
			ir.Position = fmt.Sprintf("epTypes/%d/epInfo/%d", rec.Type, rec.Index)
		}
		if !rec.IAT.IsZero() {
			t := rec.IAT.UTC()
			ir.IAT = &t
		}
		for _, f := range rec.Findings {
			if f.Warning {
				ir.Warnings = append(ir.Warnings, f.String())
			} else {
				ir.Problems = append(ir.Problems, f.String())
			}
		}
		switch {
		case !doc.OK():
			ir.Problems = append(ir.Problems, "the file as a whole has a problem, see above")
		case rec.OK():
			if err := n.acceptRecord(ctx, rec, &ir); err != nil {
				ir.Problems = append(ir.Problems, err.Error())
			}
		}
		if ir.Result == "accepted" {
			rep.Accepted++
		} else {
			rep.Rejected++
		}
		rep.EndPoints = append(rep.EndPoints, ir)
	}

	rep.Created = time.Now().UTC()
	js, _ := json.Marshal(rep)
	id, err := n.cfg.Store.AddPassportImport(store.PassportImport{Name: name, Accepted: rep.Accepted, Rejected: rep.Rejected, Report: js})
	if err != nil {
		return rep, err
	}
	rep.ID = id
	n.cfg.Log.Info("passport import", "id", id, "name", name, "accepted", rep.Accepted, "rejected", rep.Rejected)
	return rep, nil
}

func (n *Node) acceptRecord(ctx context.Context, rec *passport.Record, ir *ImportedRecord) error {
	var old *store.EndPoint
	if e, err := n.cfg.Store.EndPoint(rec.EpEUI); err == nil {
		old = &e
	}
	ep, err := EndPointOf(rec, old)
	if err != nil {
		return err
	}
	if err := ep.Check(); err != nil {
		return err
	}
	// A blueprint carried in the passport is registered and used for the end-point.
	if bp, ok := rec.Fields["blueprint"].(map[string]any); ok && ep.ProtocolDescriptor == "mioty.blueprint" {
		js, _ := json.Marshal(bp)
		res, err := n.AddBlueprint(js, "passport")
		switch {
		case err != nil:
			ir.Warnings = append(ir.Warnings, "blueprint not registered, payloads are not decoded: "+err.Error()+findingText(res.Findings))
		default:
			ep.Blueprint = res.TypeEUI
			if res.Replaced {
				ir.Warnings = append(ir.Warnings, "blueprint "+res.TypeEUI+" replaces the one stored before")
			}
		}
	}
	regs, err := n.AddEndPoint(ctx, ep)
	if err != nil {
		return err
	}
	if !rec.IAT.IsZero() {
		if err := n.cfg.Store.SetPassportIAT(ep.EUI, rec.IAT); err != nil {
			return err
		}
	}
	ir.Result = "accepted"
	ir.Registrations = regs
	if old != nil {
		ir.Warnings = append(ir.Warnings, "replaces the end-point that was stored before ("+old.Source+")")
	}
	return nil
}

// regExtraFields are the passport fields that go into SCACI reg under the same name,
// besides the ones the store has columns for. syncUphold, startIdxC and densityC only for
// the classes that use them.
var regExtraFields = []string{"ulUlp", "ulHdr", "dlUlp", "dlHdr", "dlUlpB", "dlUlpC", "dlHdrC"}

// keyFields are left out of the stored copy of the passport record.
var keyFields = map[string]bool{"nwkKey": true, "appKey": true, "encKeys": true}

// EndPointOf maps an accepted passport record to an end-point for the store and SCACI
// reg. old is the end-point stored before, if any: its name and, where the passport has
// none, its counters are kept.
//
// The short address is stored, but sent in reg only together with preAttach. preAttach
// and the counters default to false and 0. dualChan, repetition, wideCarrOff,
// longBlkDist and syncBurst have no passport field and are sent as false. appKey,
// blueprint, calib, epMeta, protocolDescriptor, keyId and keyGen stay in the AC.
func EndPointOf(rec *passport.Record, old *store.EndPoint) (store.EndPoint, error) {
	f := rec.Fields
	str := func(k string) string { s, _ := f[k].(string); return s }
	ep := store.EndPoint{
		EUI: rec.EpEUI, Class: str("epClass"), NwkKey: rec.Keys.NwkKey, AppKey: rec.Keys.AppKey,
		Profile: str("profile"), ProtocolDescriptor: str("protocolDescriptor"), Source: "passport",
	}
	if old != nil {
		ep.Name, ep.AttachCnt, ep.PacketCnt, ep.Blueprint = old.Name, old.AttachCnt, old.PacketCnt, old.Blueprint
	}
	if s := str("shAddr"); s != "" {
		sh, err := idt.ParseShortAddr(s)
		if err != nil {
			return ep, err
		}
		v := idt.ShortAddr(sh)
		ep.ShAddr = &v
	}
	ep.PreAttach, _ = f["preAttach"].(bool)
	for k, dst := range map[string]*int64{"attachCnt": &ep.AttachCnt, "packetCnt": &ep.PacketCnt} {
		if v, ok := f[k]; ok {
			i, err := wholeNumber(k, v)
			if err != nil {
				return ep, err
			}
			*dst = i
		}
	}
	if err := idt.CheckAttachCnt(uint64(ep.AttachCnt)); err != nil {
		return ep, err
	}
	if err := idt.CheckPacketCnt(uint64(ep.PacketCnt)); err != nil {
		return ep, err
	}

	extra := map[string]any{}
	numbers := []string{}
	switch ep.Class {
	case "b":
		numbers = []string{"syncUphold"}
	case "c":
		numbers = []string{"syncUphold", "startIdxC"}
		if v, ok := f["densityC"].(bool); ok {
			extra["densityC"] = v
		}
	}
	for _, k := range numbers {
		if v, ok := f[k]; ok {
			i, err := wholeNumber(k, v)
			if err != nil {
				return ep, err
			}
			extra[k] = i
		}
	}
	for _, k := range regExtraFields {
		if v, ok := f[k].(bool); ok {
			extra[k] = v
		}
	}
	if len(extra) > 0 {
		ep.RegExtra = extra
	}

	kept := make(map[string]any, len(f))
	for k, v := range f {
		if !keyFields[k] {
			kept[k] = v
		}
	}
	js, err := json.Marshal(kept)
	if err != nil {
		return ep, err
	}
	ep.Passport = js
	return ep, nil
}

// wholeNumber reads a non-negative whole number of the passport. The schema allows any
// number for some fields, SCACI needs an integer.
func wholeNumber(field string, v any) (int64, error) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%s: want a number", field)
	}
	i, err := n.Int64()
	if err != nil || i < 0 {
		return 0, fmt.Errorf("%s: %s is not a whole number of 0 or more, SCACI reg needs one", field, n)
	}
	return i, nil
}

func findingText(fs []blueprint.Finding) string {
	var parts []string
	for _, f := range fs {
		if f.Severity == "error" {
			parts = append(parts, f.ID+" "+f.Message)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, "; ") + ")"
}
