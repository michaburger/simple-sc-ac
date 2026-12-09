package node

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/oms"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
)

// CheckDecoder checks a decoder setting and writes key and address in their normal form.
func CheckDecoder(d store.Decoder) (store.Decoder, error) {
	d.Name = strings.ToLower(strings.TrimSpace(d.Name))
	switch d.Name {
	case "":
		return store.Decoder{}, nil
	case "oms":
	default:
		return d, fmt.Errorf("decoder %q: the only decoder is oms", d.Name)
	}
	if d.OMSKey != "" {
		d.OMSKey = strings.ToUpper(strings.ReplaceAll(d.OMSKey, " ", ""))
		if _, err := idt.ParseKey(d.OMSKey); err != nil {
			return d, errors.New("omsKey: want 32 hex digits")
		}
	}
	if d.OMSAddress != "" {
		a, err := oms.ParseAddress(d.OMSAddress)
		if err != nil {
			return d, err
		}
		d.OMSAddress = a.String()
	}
	return d, nil
}

// SetDecoder checks and stores the decoder of an end-point. A decoder without name
// removes it, the end-point is then decoded with its blueprint again, if it has one.
func (n *Node) SetDecoder(eui string, d store.Decoder) error {
	d, err := CheckDecoder(d)
	if err != nil {
		return err
	}
	if err := n.cfg.Store.SetDecoder(eui, d); err != nil {
		return err
	}
	n.emitChanged(eui)
	return nil
}

// FormatOMS is the uplink format (MPF) of OMS over mioty, OMS-TR08 §4.3: the payload
// starts with the one-byte MBAL-CL, then the wireless M-Bus transport layer (CI-field).
const FormatOMS = 0x83

// DecodeOMS decodes a wireless M-Bus / OMS telegram with the key and address of d. The
// values are the data records by name, and "meter" with the address and the header of
// the telegram. With format FormatOMS the first byte is the MBAL-CL: it is removed before
// decoding and returned as "mbal" in "meter" (hex). Other formats start at the CI-field.
func DecodeOMS(payload []byte, format int64, d store.Decoder) (*blueprint.Decoded, error) {
	mbal := -1
	if format == FormatOMS {
		if len(payload) < 2 {
			return nil, fmt.Errorf("oms: format 0x83 needs the MBAL-CL byte and a telegram, got %d bytes", len(payload))
		}
		mbal, payload = int(payload[0]), payload[1:]
	}
	opt := oms.Options{}
	if d.OMSKey != "" {
		k, err := hex.DecodeString(d.OMSKey)
		if err != nil {
			return nil, fmt.Errorf("omsKey: %w", err)
		}
		opt.Key = k
	}
	if d.OMSAddress != "" {
		a, err := oms.ParseAddress(d.OMSAddress)
		if err != nil {
			return nil, err
		}
		opt.Address = &a
	}
	t, err := oms.Decode(payload, opt)
	if err != nil {
		return nil, err
	}
	meter := map[string]any{"ci": fmt.Sprintf("%02X", t.CI), "securityMode": t.SecurityMode}
	if mbal >= 0 {
		meter["mbal"] = fmt.Sprintf("%02X", mbal)
	}
	if t.Meter != nil {
		meter["address"] = t.Meter.String()
		meter["id"] = fmt.Sprintf("%08X", t.Meter.ID)
		meter["manufacturer"] = t.Meter.ManufacturerLetters()
		meter["version"] = int(t.Meter.Version)
		meter["deviceType"] = int(t.Meter.DeviceType)
	}
	if t.AccessNumber >= 0 {
		meter["accessNumber"] = t.AccessNumber
		meter["status"] = t.Status
	}
	if t.MessageCounter >= 0 {
		meter["messageCounter"] = t.MessageCounter
	}
	if t.ManufacturerData != "" {
		meter["manufacturerData"] = t.ManufacturerData
	}
	out := &blueprint.Decoded{OK: true, Values: map[string]any{"meter": meter}}
	for _, r := range t.Records {
		out.Values[r.Name] = r.Value
		out.Fields = append(out.Fields, blueprint.Field{Name: r.Name, Label: label(r), Unit: r.Unit, Value: r.Value})
	}
	return out, nil
}

// label describes a record in words, e.g. "volume, storage 1".
func label(r oms.Record) string {
	parts := []string{r.Quantity}
	if r.Function != "" {
		parts = append(parts, r.Function)
	}
	if r.Storage != 0 {
		parts = append(parts, "storage "+strconv.Itoa(r.Storage))
	}
	if r.Tariff != 0 {
		parts = append(parts, "tariff "+strconv.Itoa(r.Tariff))
	}
	if r.Subunit != 0 {
		parts = append(parts, "subunit "+strconv.Itoa(r.Subunit))
	}
	parts = append(parts, r.Notes...)
	return strings.Join(parts, ", ")
}

// decodeOMS decodes a stored uplink with the OMS decoder of its end-point and stores the
// values or the reason it failed. The key is never logged.
func (n *Node) decodeOMS(id int64, ep store.EndPoint, d store.Decoder, format int64, data []byte) *blueprint.Decoded {
	dec, err := DecodeOMS(data, format, d)
	if err != nil {
		n.cfg.Log.Warn("uplink not decoded", "epEui", ep.EUI, "decoder", "oms", "err", err)
		_ = n.cfg.Store.SetDecoded(id, "", err.Error())
		return nil
	}
	values, _ := json.Marshal(dec.Values)
	_ = n.cfg.Store.SetDecoded(id, string(values), "")
	return dec
}
