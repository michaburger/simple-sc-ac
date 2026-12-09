package oms

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"
)

// The telegrams and keys below are the public examples of OMS Specification Volume 2,
// Annex N, as collected in the test fixtures of m-bus-parser. The keys are example keys
// of the specification, not keys of a device.
const (
	// N.2.1: gas meter, mode 5, short transport header, wireless format A with CRCs.
	annexN21    = "2E44931578563412330333637A2A0020055923C95AAA26D1B2E7493B2A8B013EC4A6F6D3529B520EDFF0EA6DEFC955B29D6D69EBF3EC8A"
	annexN21Key = "0102030405060708090A0B0C0D0E0F11"
	// The same telegram without the CRCs (the link layer as a gateway forwards it).
	annexN21NoCRC = "2E4493157856341233037A2A0020055923C95AAA26D1B2E7493B013EC4A6F6D3529B520EDFF0EA6DEFC99D6D69EBF3"
	// N.2.3: heat meter, mode 5, 9 records.
	annexN23    = "3E442423785634122A049DCC7A2600300592A97F11B47AE85E72B201FA91C6AA6443828BE71BB9ECF1BAE8A074E9E12986ABFA448DDABCECF61750055922852E0ECD93B9B2AB7651A6"
	annexN23Key = "D351D90E58C8E8C8EFCDAB8967452301"
	// N.2.5 / N.6: heat cost allocator behind a radio adapter: extended link layer and long
	// transport header, mode 5.
	annexN6    = "294493444433221155086CB17288776655934455080004100500DFE227F9A782146D1513581CD2F83F3904015B196109"
	annexN6Key = "000102030405060708090A0B0C0D0E0F"
	// Mode 7 with authentication and fragmentation layer.
	annexMode7    = "434493157856341233038C2075900F002C25B30A000021924D4F2FB66E017A75002007109058475F4BC91DF878B80A1B0F98B629024AAC727942BFC549233C0140829B93"
	annexMode7Key = "000102030405060708090A0B0C0D0E0F"
)

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func values(tg *Telegram) map[string]any {
	m := map[string]any{}
	for _, r := range tg.Records {
		m[r.Name] = r.Value
	}
	return m
}

func TestMode5ShortHeader(t *testing.T) {
	for name, frame := range map[string]string{"format A": annexN21, "no CRC": annexN21NoCRC, "no L-field": annexN21NoCRC[2:]} {
		tg, err := Decode(mustHex(t, frame), Options{Key: mustHex(t, annexN21Key)})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v := values(tg)
		if v["volume"] != 28504.27 || v["dateTime"] != "2008-05-31T23:50:00" || v["errorFlags"] != int64(0) || len(tg.Records) != 3 {
			t.Fatalf("%s: %v", name, v)
		}
		if tg.Meter.String() != "12345678-1593-33-03" || tg.Meter.ManufacturerLetters() != "ELS" || tg.SecurityMode != 5 || tg.AccessNumber != 0x2A || tg.CField != 0x44 {
			t.Fatalf("%s: %+v %s", name, tg, tg.Meter)
		}
		if tg.Records[0].Unit != "m3" {
			t.Fatalf("%s: %+v", name, tg.Records[0])
		}
	}
}

func TestMode5WithoutLinkLayer(t *testing.T) {
	tpl := mustHex(t, annexN21NoCRC[20:]) // starts at CI 7A
	if _, err := Decode(tpl, Options{Key: mustHex(t, annexN21Key)}); !errors.Is(err, ErrNoAddress) {
		t.Fatal(err)
	}
	a, err := ParseAddress("12345678-ELS-33-03")
	if err != nil {
		t.Fatal(err)
	}
	tg, err := Decode(tpl, Options{Key: mustHex(t, annexN21Key), Address: &a})
	if err != nil || values(tg)["volume"] != 28504.27 || tg.CField != -1 {
		t.Fatalf("%v %+v", err, tg)
	}
}

func TestMode5HeatMeter(t *testing.T) {
	tg, err := Decode(mustHex(t, annexN23), Options{Key: mustHex(t, annexN23Key)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"energy": int64(2850427000), "volume": 703.476, "energy_storage1": int64(1445419000), "date_storage1": "2007-12-31",
		"volumeFlow": 0.127, "power": 329.7, "flowTemperature": 44.3, "returnTemperature": 25.1, "errorFlags": int64(0),
	}
	got := values(tg)
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s = %v (%T), want %v", k, got[k], got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Fatal(got)
	}
}

func TestMode5LongHeaderBehindELL(t *testing.T) {
	tg, err := Decode(mustHex(t, annexN6), Options{Key: mustHex(t, annexN6Key)})
	if err != nil {
		t.Fatal(err)
	}
	v := values(tg)
	if v["hcaUnits"] != int64(1234) || v["hcaUnits_storage1"] != int64(23456) || v["date_storage1"] != "2007-04-30" || v["flowTemperature"] != int64(25) {
		t.Fatal(v)
	}
	// The meter is the one in the long transport header, not the radio adapter.
	if tg.CI != 0x72 || tg.Meter.String() != "55667788-4493-55-08" {
		t.Fatalf("%02X %s", tg.CI, tg.Meter)
	}
}

func TestMode7(t *testing.T) {
	tg, err := Decode(mustHex(t, annexMode7), Options{Key: mustHex(t, annexMode7Key)})
	if err != nil {
		t.Fatal(err)
	}
	if tg.SecurityMode != 7 || tg.MessageCounter != 2739 || len(tg.Records) != 3 || values(tg)["volume"] != 28504.27 {
		t.Fatalf("%+v %v", tg, values(tg))
	}
	// One changed byte in the authenticated part: the MAC does not fit.
	bad := mustHex(t, annexMode7)
	bad[len(bad)-1] ^= 1
	if _, err := Decode(bad, Options{Key: mustHex(t, annexMode7Key)}); !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
}

func TestKeyErrors(t *testing.T) {
	f := mustHex(t, annexN21)
	if _, err := Decode(f, Options{}); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	if _, err := Decode(f, Options{Key: make([]byte, 16)}); !errors.Is(err, ErrDecrypt) {
		t.Fatal(err)
	}
	if _, err := Decode(f, Options{Key: make([]byte, 8)}); err == nil {
		t.Fatal("short key accepted")
	}
	if _, err := Decode(mustHex(t, annexMode7), Options{Key: make([]byte, 16)}); !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
}

// TestGeneratedTelegram encrypts a telegram with a generated key and decodes it.
func TestGeneratedTelegram(t *testing.T) {
	sum := sha256.Sum256([]byte("simple-sc-ac oms test key"))
	key := sum[:16]
	a := Address{ID: 0x03146738, Manufacturer: 0x25B3, Version: 0x01, DeviceType: 0x37}
	plain := []byte{
		0x2F, 0x2F,
		0x04, 0x13, 0x39, 0x30, 0x00, 0x00, // volume 12345 l, 32 bit integer
		0x82, 0x01, 0x13, 0x10, 0x27, // volume storage 2 (DIFE), 10000 l, 16 bit
		0x0A, 0x5A, 0x15, 0x02, // flow temperature 21.5 °C, BCD
		0x05, 0x2E, 0x00, 0x00, 0x48, 0xC1, // power -12.5 kW, real
		0x2F, 0x2F, 0x2F, 0x2F, 0x2F, 0x2F, 0x2F, 0x2F, 0x2F, // fill to 32 bytes
	}
	access := byte(0x5C)
	c, _ := aes.NewCipher(key)
	iv := append(a.wire(), bytes.Repeat([]byte{access}, 8)...)
	enc := make([]byte, len(plain))
	cipher.NewCBCEncrypter(c, iv).CryptBlocks(enc, plain)
	tpl := append([]byte{0x7A, access, 0x00, 0x20, 0x05}, enc...) // 2 encrypted blocks, mode 5
	link := append([]byte{0x44}, a.wire()...)
	frame := append([]byte{byte(len(link) + len(tpl))}, append(link, tpl...)...)

	for name, opt := range map[string]struct {
		f   []byte
		opt Options
	}{"link layer": {frame, Options{Key: key}}, "transport only": {tpl, Options{Key: key, Address: &a}}} {
		tg, err := Decode(opt.f, opt.opt)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		v := values(tg)
		if v["volume"] != 12.345 || v["volume_storage2"] != 10.0 || v["flowTemperature"] != 21.5 || v["power"] != -12500.0 || len(v) != 4 {
			t.Fatalf("%s: %v", name, v)
		}
		if tg.Records[1].Storage != 2 || tg.Records[3].Unit != "W" || tg.Meter.String() != "03146738-25B3-01-37" || tg.Meter.ManufacturerLetters() != "IMS" {
			t.Fatalf("%s: %+v", name, tg.Records)
		}
	}
}

func TestUnencrypted(t *testing.T) {
	// Annex N.6 with configuration field 0005: mode 5, but no encrypted block.
	body := "4493444433221155378C00757288776655934455080004" + "0005" + "2F2F0B6E341200426CFE044B6E563402" + "0CFD1078563412"
	frame := mustHex(t, body)
	frame = append([]byte{byte(len(frame))}, frame...)
	tg, err := Decode(frame, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if v := values(tg); v["customerLocation"] != int64(12345678) || len(v) != 4 {
		t.Fatal(v)
	}
}

func TestParseAddress(t *testing.T) {
	for in, want := range map[string]string{
		"03146738-25B3-01-37":  "03146738-25B3-01-37",
		"03146738-ims-01-37":   "03146738-25B3-01-37",
		" 12345678-1593-33-03": "12345678-1593-33-03",
	} {
		a, err := ParseAddress(in)
		if err != nil || a.String() != want {
			t.Errorf("%q: %v %s", in, err, a)
		}
	}
	for _, in := range []string{"", "0314673-25B3-01-37", "0314673A-25B3-01-37", "03146738-25B-01-37", "03146738-25B3-1-37", "03146738-I1S-01-37"} {
		if _, err := ParseAddress(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestBrokenFrames(t *testing.T) {
	for _, s := range []string{"", "7A", "7A00", "72", "44", "8C20", "7800", "780C14"} {
		b, _ := hex.DecodeString(s)
		if _, err := Decode(b, Options{}); err == nil {
			t.Errorf("%q decoded", s)
		}
	}
	// mode 5 with block count 15 ("all that follow") and less than one block
	a, _ := ParseAddress("12345678-ELS-33-03")
	if _, err := Decode(mustHex(t, "7A0000F005AABBCC"), Options{Key: make([]byte, 16), Address: &a}); err == nil {
		t.Error("mode 5 without a whole block decoded")
	}
}
