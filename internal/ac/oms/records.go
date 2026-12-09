package oms

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Record is one data record of the application layer.
type Record struct {
	// Name is unique within the telegram: the quantity, then the function, storage
	// number, tariff and subunit when they are not the default, e.g. volume,
	// volume_storage1, energy_tariff2, power_max.
	Name     string `json:"name"`
	Quantity string `json:"quantity"`
	// Value is a number (float64 or int64), a text, or a date as text (2006-01-02 or
	// 2006-01-02T15:04:05, or 15:04:05 for a time). Nil for a record without data.
	Value    any    `json:"value"`
	Unit     string `json:"unit,omitempty"`
	Function string `json:"function,omitempty"` // instantaneous, maximum, minimum, error
	Storage  int    `json:"storage,omitempty"`
	Tariff   int    `json:"tariff,omitempty"`
	Subunit  int    `json:"subunit,omitempty"`
	// Notes lists VIF extensions this decoder does not apply to the value.
	Notes []string `json:"notes,omitempty"`
}

var functions = [4]string{"instantaneous", "maximum", "minimum", "error"}

// records decodes the data records (EN 13757-3 variable data structure).
func (t *Telegram) records(d []byte) error {
	used := map[string]int{}
	for i := 0; i < len(d); {
		dif := d[i]
		i++
		switch dif {
		case 0x2F: // idle filler
			continue
		case 0x0F, 0x1F: // manufacturer specific data follows
			t.ManufacturerData = strings.ToUpper(hex.EncodeToString(d[i:]))
			return nil
		}
		if dif&0x0F == 0x0F {
			return fmt.Errorf("oms: record at byte %d: special function DIF %02X", i-1, dif)
		}
		coding := dif & 0x0F
		r := Record{Function: functions[dif>>4&3], Storage: int(dif >> 6 & 1)}
		for n := 0; dif&0x80 != 0; n++ {
			if i >= len(d) || n >= 10 {
				return fmt.Errorf("oms: record at byte %d: DIFE missing", i)
			}
			dife := d[i]
			i++
			r.Storage |= int(dife&0x0F) << (1 + 4*n)
			r.Tariff |= int(dife>>4&3) << (2 * n)
			r.Subunit |= int(dife>>6&1) << n
			dif = dif&0x7F | dife&0x80
		}
		vi, n, err := readVIB(d[i:])
		if err != nil {
			return fmt.Errorf("oms: record at byte %d: %w", i, err)
		}
		i += n
		size, lvar := dataSize(coding, d[i:])
		if size < 0 || i+size > len(d) {
			return fmt.Errorf("oms: record at byte %d: data too short", i)
		}
		raw := d[i : i+size]
		i += size
		r.Quantity, r.Unit, r.Notes = vi.quantity, vi.unit, vi.notes
		if r.Function == "instantaneous" {
			r.Function = ""
		}
		v, err := value(coding, lvar, raw, vi)
		if err != nil {
			return fmt.Errorf("oms: record %s: %w", r.Quantity, err)
		}
		r.Value = v
		r.Name = recordName(r, used)
		t.Records = append(t.Records, r)
	}
	return nil
}

func recordName(r Record, used map[string]int) string {
	name := r.Quantity
	if r.Function != "" {
		name += "_" + map[string]string{"maximum": "max", "minimum": "min", "error": "error"}[r.Function]
	}
	if r.Storage != 0 {
		name += "_storage" + strconv.Itoa(r.Storage)
	}
	if r.Tariff != 0 {
		name += "_tariff" + strconv.Itoa(r.Tariff)
	}
	if r.Subunit != 0 {
		name += "_subunit" + strconv.Itoa(r.Subunit)
	}
	used[name]++
	if n := used[name]; n > 1 {
		name += "_" + strconv.Itoa(n)
	}
	return name
}

// dataSize is the size of the data field, -1 if it cannot be read. lvar is the LVAR
// byte of a variable length field.
func dataSize(coding byte, d []byte) (int, int) {
	switch coding {
	case 0x0, 0x8:
		return 0, -1
	case 0x1, 0x9:
		return 1, -1
	case 0x2, 0xA:
		return 2, -1
	case 0x3, 0xB:
		return 3, -1
	case 0x4, 0x5, 0xC:
		return 4, -1
	case 0x6, 0xE:
		return 6, -1
	case 0x7:
		return 8, -1
	case 0xD:
		if len(d) == 0 {
			return -1, -1
		}
		l := int(d[0])
		switch {
		case l <= 0xBF:
			return 1 + l, l
		case l >= 0xC0 && l <= 0xC9, l >= 0xD0 && l <= 0xD9:
			return 1 + l&0x0F, l
		case l >= 0xE0 && l <= 0xEF:
			return 1 + l - 0xE0, l
		case l >= 0xF0 && l <= 0xF4:
			return 1 + 4*(l-0xEC), l
		case l == 0xF5:
			return 1 + 48, l
		case l == 0xF6:
			return 1 + 64, l
		}
	}
	return -1, -1
}

// value decodes the data field and applies the scale of the VIF.
func value(coding byte, lvar int, raw []byte, vi vib) (any, error) {
	if vi.date {
		return dateValue(coding, raw)
	}
	switch coding {
	case 0x0, 0x8:
		return nil, nil
	case 0x1, 0x2, 0x3, 0x4, 0x6, 0x7:
		return scaled(signed(raw), vi), nil
	case 0x5:
		f := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw)))
		return f * math.Pow10(vi.scale), nil
	case 0x9, 0xA, 0xB, 0xC, 0xE:
		v, err := bcd(raw)
		if err != nil {
			return nil, err
		}
		return scaled(v, vi), nil
	case 0xD:
		body := raw[1:]
		switch {
		case lvar <= 0xBF:
			return reversedText(body), nil
		case lvar >= 0xC0 && lvar <= 0xC9:
			v, err := bcd(body)
			if err != nil {
				return nil, err
			}
			return scaled(v, vi), nil
		case lvar >= 0xD0 && lvar <= 0xD9:
			v, err := bcd(body)
			if err != nil {
				return nil, err
			}
			return scaled(-v, vi), nil
		case len(body) <= 8:
			return scaled(signed(body), vi), nil
		default:
			return strings.ToUpper(hex.EncodeToString(body)), nil
		}
	}
	return nil, fmt.Errorf("data coding %X not supported", coding)
}

// scaled applies the decimal scale: an integer stays an integer for a scale of 0 or more.
func scaled(v int64, vi vib) any {
	switch {
	case vi.scale == 0:
		return v
	case vi.scale > 0 && vi.scale < 18:
		return v * int64(math.Pow10(vi.scale))
	default:
		// Dividing by a power of ten gives the nearest float, e.g. 0.001 and not
		// 0.0010000000000000002.
		return float64(v) / math.Pow10(-vi.scale)
	}
}

// signed reads a little endian two's complement integer (type B).
func signed(b []byte) int64 {
	var v uint64
	for i := len(b) - 1; i >= 0; i-- {
		v = v<<8 | uint64(b[i])
	}
	if n := uint(len(b)) * 8; n < 64 && v&(1<<(n-1)) != 0 {
		v |= ^uint64(0) << n
	}
	return int64(v)
}

// bcd reads a little endian BCD number (type A). F in the highest digit is a minus sign.
func bcd(b []byte) (int64, error) {
	var v int64
	neg := false
	for i := len(b) - 1; i >= 0; i-- {
		hi, lo := b[i]>>4, b[i]&0x0F
		if i == len(b)-1 && hi == 0x0F {
			neg, hi = true, 0
		}
		if hi > 9 || lo > 9 {
			return 0, fmt.Errorf("invalid BCD %X", b)
		}
		v = v*100 + int64(hi)*10 + int64(lo)
	}
	if neg {
		v = -v
	}
	return v, nil
}

func reversedText(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		out[len(b)-1-i] = c
	}
	return string(out)
}

// dateValue decodes the date types G (2 bytes), F (4 bytes), J (3 bytes, time only) and
// I (6 bytes) of EN 13757-3 annex A.
func dateValue(coding byte, b []byte) (any, error) {
	year := func(dayByte, monthByte byte) int { return 2000 + (int(dayByte>>5) | int(monthByte&0xF0)>>1) }
	switch len(b) {
	case 2: // G
		return fmt.Sprintf("%04d-%02d-%02d", year(b[0], b[1]), b[1]&0x0F, b[0]&0x1F), nil
	case 4: // F
		return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:00", year(b[2], b[3]), b[3]&0x0F, b[2]&0x1F, b[1]&0x1F, b[0]&0x3F), nil
	case 3: // J
		return fmt.Sprintf("%02d:%02d:%02d", b[2]&0x1F, b[1]&0x3F, b[0]&0x3F), nil
	case 6: // I
		return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d", year(b[3], b[4]), b[4]&0x0F, b[3]&0x1F, b[2]&0x1F, b[1]&0x3F, b[0]&0x3F), nil
	}
	return strings.ToUpper(hex.EncodeToString(b)), nil
}
