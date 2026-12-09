// Package oms decodes wireless M-Bus (EN 13757-4) and OMS telegrams: link layer,
// extended link layer, transport layer, OMS security modes 0, 5 and 7, and the data
// records of the application layer (EN 13757-3).
//
// The decoding rules and the value tables are ported from m-bus-parser by Michael Aebli
// (https://github.com/maebli/m-bus-parser), MIT License:
//
//	Copyright (c) 2024 Maebli
//
//	Permission is hereby granted, free of charge, to any person obtaining a copy of this
//	software and associated documentation files (the "Software"), to deal in the Software
//	without restriction, including without limitation the rights to use, copy, modify,
//	merge, publish, distribute, sublicense, and/or sell copies of the Software, and to
//	permit persons to whom the Software is furnished to do so, subject to the following
//	conditions:
//
//	The above copyright notice and this permission notice shall be included in all copies
//	or substantial portions of the Software.
//
//	THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED,
//	INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A
//	PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT
//	HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF
//	CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE
//	OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
package oms

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/michaburger/simple-sc-ac/internal/common/mcrypto"
)

// Errors a caller may want to tell apart.
var (
	ErrNoKey          = errors.New("oms: the telegram is encrypted and no key is set")
	ErrDecrypt        = errors.New("oms: decryption failed, wrong key?")
	ErrAuthentication = errors.New("oms: message authentication failed, wrong key?")
	ErrNoAddress      = errors.New("oms: mode 5 needs the meter address, the telegram has no link layer: set the address")
)

// Address is the wM-Bus address of a meter: identification number, manufacturer,
// version and device type.
type Address struct {
	ID           uint32 // the eight BCD digits as a number, e.g. 03146738 is 0x03146738
	Manufacturer uint16
	Version      byte
	DeviceType   byte
}

// ParseAddress reads an address written as ID-MAN-VV-TT, e.g. 03146738-25B3-01-37: eight
// digits of the identification number, the manufacturer code as four hex digits or three
// letters, version and device type as two hex digits each.
func ParseAddress(s string) (Address, error) {
	var a Address
	p := strings.Split(strings.TrimSpace(s), "-")
	if len(p) != 4 || len(p[0]) != 8 || len(p[2]) != 2 || len(p[3]) != 2 {
		return a, fmt.Errorf("oms: address %q: want ID-MAN-VV-TT, e.g. 03146738-25B3-01-37", s)
	}
	id, err := strconv.ParseUint(p[0], 16, 32)
	if err != nil || !bcdOK(uint32(id)) {
		return a, fmt.Errorf("oms: address %q: identification number must be 8 decimal digits", s)
	}
	a.ID = uint32(id)
	switch len(p[1]) {
	case 4:
		m, err := strconv.ParseUint(p[1], 16, 16)
		if err != nil {
			return a, fmt.Errorf("oms: address %q: manufacturer: %w", s, err)
		}
		a.Manufacturer = uint16(m)
	case 3:
		m, ok := manufacturerFromLetters(p[1])
		if !ok {
			return a, fmt.Errorf("oms: address %q: manufacturer must be three letters A to Z", s)
		}
		a.Manufacturer = m
	default:
		return a, fmt.Errorf("oms: address %q: manufacturer must be 4 hex digits or 3 letters", s)
	}
	v, err1 := strconv.ParseUint(p[2], 16, 8)
	t, err2 := strconv.ParseUint(p[3], 16, 8)
	if err1 != nil || err2 != nil {
		return a, fmt.Errorf("oms: address %q: version and device type are 2 hex digits", s)
	}
	a.Version, a.DeviceType = byte(v), byte(t)
	return a, nil
}

// String writes the address as ParseAddress reads it.
func (a Address) String() string {
	return fmt.Sprintf("%08X-%04X-%02X-%02X", a.ID, a.Manufacturer, a.Version, a.DeviceType)
}

// ManufacturerLetters is the three-letter code of the manufacturer, e.g. "KAM".
func (a Address) ManufacturerLetters() string {
	m := a.Manufacturer & 0x7FFF
	return string([]byte{byte(m>>10&0x1F) + 64, byte(m>>5&0x1F) + 64, byte(m&0x1F) + 64})
}

func manufacturerFromLetters(s string) (uint16, bool) {
	s = strings.ToUpper(s)
	var m uint16
	for i := 0; i < 3; i++ {
		c := s[i]
		if c < 'A' || c > 'Z' {
			return 0, false
		}
		m = m<<5 | uint16(c-64)
	}
	return m, true
}

func bcdOK(v uint32) bool {
	for i := 0; i < 8; i++ {
		if v>>(4*i)&0xF > 9 {
			return false
		}
	}
	return true
}

// wire is the address as sent: manufacturer, ID, version, type, little endian.
func (a Address) wire() []byte {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint16(b, a.Manufacturer)
	binary.LittleEndian.PutUint32(b[2:], a.ID)
	b[6], b[7] = a.Version, a.DeviceType
	return b
}

func addressFrom(m []byte, id []byte, version, typ byte) Address {
	return Address{Manufacturer: binary.LittleEndian.Uint16(m), ID: binary.LittleEndian.Uint32(id), Version: version, DeviceType: typ}
}

// Options for Decode.
type Options struct {
	// Key is the AES-128 key of the meter, nil for a telegram without encryption.
	Key []byte
	// Address is used when the telegram carries no address of the meter, e.g. a frame
	// that starts at the transport layer with a short header.
	Address *Address
}

// Telegram is a decoded telegram.
type Telegram struct {
	// Meter is the address of the meter: from the long transport header, else from the
	// link layer, else from Options.
	Meter *Address
	// CField is the link layer C-field, -1 without link layer.
	CField       int
	CI           byte // CI-field of the transport layer
	AccessNumber int  // -1 without transport header
	Status       int  // -1 without transport header
	SecurityMode int
	// MessageCounter is the AFL message counter of mode 7, -1 without.
	MessageCounter int64
	Records        []Record
	// ManufacturerData are the bytes after DIF 0F or 1F, upper case hex.
	ManufacturerData string
}

// Decode decodes a telegram. The frame may start with the L-field, with the C-field of
// the link layer, or with the CI-field of the (extended) link or transport layer, which
// covers the usual ways a gateway forwards a wM-Bus telegram. Format A CRCs are removed
// when they check.
func Decode(frame []byte, opt Options) (*Telegram, error) {
	if len(opt.Key) != 0 && len(opt.Key) != 16 {
		return nil, errors.New("oms: the key must be 16 bytes")
	}
	d, err := stripLink(frame)
	if err != nil {
		return nil, err
	}
	t := &Telegram{CField: -1, AccessNumber: -1, Status: -1, MessageCounter: -1}
	if len(d) >= 10 && isCField(d[0]) && isCI(d[9]) {
		t.CField = int(d[0])
		a := addressFrom(d[1:3], d[3:7], d[7], d[8])
		t.Meter = &a
		d = d[9:]
	} else if opt.Address != nil {
		a := *opt.Address
		t.Meter = &a
	}
	return t, t.transport(d, opt)
}

// isCField reports the link layer C-fields of EN 13757-4 that carry data.
func isCField(c byte) bool {
	switch c {
	case 0x44, 0x46, 0x47, 0x48, 0x53, 0x73, 0x08, 0x18, 0x28, 0x38, 0x06, 0x00, 0x10, 0x20, 0x30, 0x40:
		return true
	}
	return false
}

// isCI reports the CI-fields this decoder follows.
func isCI(ci byte) bool {
	switch ci {
	case 0x72, 0x78, 0x7A, 0x8C, 0x8D, 0x8E, 0x8F, 0x90:
		return true
	}
	return false
}

// stripLink removes the L-field and, for format A, the CRCs.
func stripLink(f []byte) ([]byte, error) {
	if len(f) == 0 {
		return nil, errors.New("oms: empty payload")
	}
	if len(f) >= 12 && isCField(f[1]) && crc16(f[:10]) == binary.BigEndian.Uint16(f[10:12]) {
		out, ok := stripFormatA(f)
		if ok {
			return out, nil
		}
	}
	if int(f[0]) == len(f)-1 && len(f) > 1 && isCField(f[1]) {
		return f[1:], nil
	}
	if int(f[0]) == len(f)-3 && len(f) > 3 && isCField(f[1]) && crc16(f[:len(f)-2]) == binary.BigEndian.Uint16(f[len(f)-2:]) {
		return f[1 : len(f)-2], nil // format B with its CRC at the end
	}
	return f, nil
}

// stripFormatA removes the CRC after the first 10 bytes and after every further block of
// 16 bytes. The L-field is dropped.
func stripFormatA(f []byte) ([]byte, bool) {
	out := append([]byte(nil), f[1:10]...)
	rest := f[12:]
	for len(rest) > 0 {
		n := min(16, len(rest)-2)
		if n <= 0 || crc16(rest[:n]) != binary.BigEndian.Uint16(rest[n:n+2]) {
			return nil, false
		}
		out = append(out, rest[:n]...)
		rest = rest[n+2:]
	}
	return out, true
}

// crc16 is the CRC of EN 13757: polynomial 0x3D65, initial value 0, inverted.
func crc16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x3D65
			} else {
				crc <<= 1
			}
		}
	}
	return ^crc
}

// transport handles the extended link layer, the authentication and fragmentation layer
// and the transport layer, then the data records.
func (t *Telegram) transport(d []byte, opt Options) error {
	var afl *aflHeader
	for {
		if len(d) == 0 {
			return errors.New("oms: no CI-field")
		}
		switch ci := d[0]; ci {
		case 0x8C, 0x8D, 0x8E, 0x8F: // extended link layer I to IV
			n := map[byte]int{0x8C: 3, 0x8D: 9, 0x8E: 11, 0x8F: 17}[ci]
			if len(d) < n {
				return errors.New("oms: extended link layer too short")
			}
			if ci == 0x8E || ci == 0x8F {
				a := addressFrom(d[3:5], d[5:9], d[9], d[10])
				if t.Meter == nil {
					t.Meter = &a
				}
			}
			if ci == 0x8D || ci == 0x8F {
				sn := binary.LittleEndian.Uint32(d[n-6 : n-2])
				if sn>>29 != 0 {
					return errors.New("oms: extended link layer encryption is not supported")
				}
			}
			d = d[n:]
		case 0x90:
			h, rest, err := parseAFL(d)
			if err != nil {
				return err
			}
			afl, d = h, rest
			t.MessageCounter = int64(h.counter)
		case 0x78:
			t.CI = ci
			return t.records(d[1:])
		case 0x7A, 0x72:
			return t.tpl(d, afl, opt)
		default:
			return fmt.Errorf("oms: CI-field %02X is not supported", ci)
		}
	}
}

// tpl reads a short (7A) or long (72) transport header and decrypts what follows.
func (t *Telegram) tpl(d []byte, afl *aflHeader, opt Options) error {
	transport := d
	t.CI = d[0]
	var h []byte
	if t.CI == 0x72 {
		if len(d) < 13 {
			return errors.New("oms: long transport header too short")
		}
		a := addressFrom(d[5:7], d[1:5], d[7], d[8])
		t.Meter = &a
		h, d = d[9:13], d[13:]
	} else {
		if len(d) < 5 {
			return errors.New("oms: short transport header too short")
		}
		h, d = d[1:5], d[5:]
	}
	t.AccessNumber, t.Status = int(h[0]), int(h[1])
	cf := binary.LittleEndian.Uint16(h[2:4])
	t.SecurityMode = int(cf >> 8 & 0x1F)
	blocks := int(cf >> 4 & 0x0F)
	switch t.SecurityMode {
	case 0:
		return t.records(d)
	case 5:
		if blocks == 0 {
			return t.records(d)
		}
		if opt.Key == nil {
			return ErrNoKey
		}
		if t.Meter == nil {
			return ErrNoAddress
		}
		n := blocks * 16
		if blocks == 15 {
			n = len(d) / 16 * 16
		}
		if n == 0 || n > len(d) {
			return fmt.Errorf("oms: %d encrypted blocks, but %d bytes", blocks, len(d))
		}
		iv := append(t.Meter.wire(), bytes.Repeat([]byte{h[0]}, 8)...)
		plain, err := cbcDecrypt(opt.Key, iv, d[:n])
		if err != nil {
			return err
		}
		if plain[0] != 0x2F || plain[1] != 0x2F {
			return ErrDecrypt
		}
		return t.records(append(plain, d[n:]...))
	case 7:
		return t.mode7(transport, d, cf, afl, opt)
	default:
		return fmt.Errorf("oms: security mode %d is not supported", t.SecurityMode)
	}
}

// mode7 checks the AFL MAC and decrypts with a key derived from the meter key (OMS
// Volume 2, AES-CBC with IV 0 and KDF-A).
func (t *Telegram) mode7(transport, d []byte, cf uint16, afl *aflHeader, opt Options) error {
	if afl == nil {
		return errors.New("oms: mode 7 without authentication and fragmentation layer")
	}
	if opt.Key == nil {
		return ErrNoKey
	}
	if t.Meter == nil {
		return ErrNoAddress
	}
	if len(d) < 1 {
		return errors.New("oms: mode 7 without configuration field extension")
	}
	ext := d[0]
	if ext&0xB0 != 0x10 { // KDF-A, reserved bits clear
		return fmt.Errorf("oms: configuration field extension %02X is not supported", ext)
	}
	d = d[1:]
	if ext&0x40 != 0 { // key version follows
		if len(d) < 1 {
			return errors.New("oms: key version missing")
		}
		d = d[1:]
	}
	id := t.Meter.ID
	macKey, err := kdf(opt.Key, 0x01, afl.counter, id)
	if err != nil {
		return err
	}
	msg := []byte{afl.control}
	msg = binary.LittleEndian.AppendUint32(msg, afl.counter)
	if afl.length != nil {
		msg = binary.LittleEndian.AppendUint16(msg, *afl.length)
	}
	msg = append(msg, transport...)
	full, err := mcrypto.CMAC(macKey, msg)
	if err != nil {
		return err
	}
	if !bytes.Equal(full[:len(afl.mac)], afl.mac) {
		return ErrAuthentication
	}
	blocks := int(cf >> 4 & 0x0F)
	n := blocks * 16
	if blocks == 15 {
		n = len(d)
	}
	if n > len(d) || n%16 != 0 {
		return fmt.Errorf("oms: %d encrypted bytes, but %d bytes", n, len(d))
	}
	if n == 0 {
		return t.records(d)
	}
	encKey, err := kdf(opt.Key, 0x00, afl.counter, id)
	if err != nil {
		return err
	}
	plain, err := cbcDecrypt(encKey, make([]byte, 16), d[:n])
	if err != nil {
		return err
	}
	if plain[0] != 0x2F || plain[1] != 0x2F {
		return ErrDecrypt
	}
	if cf&0x08 != 0 { // padding at the end of the encrypted part
		p := int(plain[n-1])
		if p < 1 || p > 16 || p > n-2 {
			return ErrDecrypt
		}
		plain = plain[:n-p]
	}
	return t.records(append(plain[2:], d[n:]...))
}

// kdf derives a key: AES-CMAC over D, the message counter, the meter ID and padding 07.
func kdf(key []byte, d byte, counter uint32, id uint32) ([]byte, error) {
	in := make([]byte, 16)
	for i := range in {
		in[i] = 0x07
	}
	in[0] = d
	binary.LittleEndian.PutUint32(in[1:5], counter)
	binary.LittleEndian.PutUint32(in[5:9], id)
	return mcrypto.CMAC(key, in)
}

func cbcDecrypt(key, iv, data []byte) ([]byte, error) {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	cipher.NewCBCDecrypter(c, iv).CryptBlocks(out, data)
	return out, nil
}

type aflHeader struct {
	control byte
	counter uint32
	length  *uint16
	mac     []byte
}

// parseAFL reads an unfragmented authentication and fragmentation layer (CI 90) and
// returns what follows it.
func parseAFL(d []byte) (*aflHeader, []byte, error) {
	if len(d) < 2 || len(d) < 2+int(d[1]) {
		return nil, nil, errors.New("oms: AFL too short")
	}
	h, rest := d[2:2+int(d[1])], d[2+int(d[1]):]
	if len(h) < 3 {
		return nil, nil, errors.New("oms: AFL too short")
	}
	fcl := binary.LittleEndian.Uint16(h[:2])
	mcl := h[2]
	h = h[3:]
	if fcl&0xC1FF != 0 {
		return nil, nil, errors.New("oms: fragmented telegrams are not supported")
	}
	if fcl&0x2C00 != 0x2C00 || mcl&0x80 != 0 || mcl&0x20 == 0 ||
		(fcl&0x0200 != 0) != (mcl&0x10 != 0) || (fcl&0x1000 != 0) != (mcl&0x40 != 0) {
		return nil, nil, errors.New("oms: AFL authentication fields not supported")
	}
	a := &aflHeader{control: mcl}
	if fcl&0x0200 != 0 { // key information
		if len(h) < 2 {
			return nil, nil, errors.New("oms: AFL too short")
		}
		h = h[2:]
	}
	if len(h) < 4 {
		return nil, nil, errors.New("oms: AFL too short")
	}
	a.counter = binary.LittleEndian.Uint32(h)
	h = h[4:]
	n := map[byte]int{5: 8, 6: 12, 7: 16}[mcl&0x0F]
	if n == 0 || len(h) < n {
		return nil, nil, errors.New("oms: AFL authentication type not supported")
	}
	a.mac, h = h[:n], h[n:]
	if fcl&0x1000 != 0 {
		if len(h) != 2 {
			return nil, nil, errors.New("oms: AFL message length")
		}
		l := binary.LittleEndian.Uint16(h)
		if int(l) != len(rest) {
			return nil, nil, errors.New("oms: AFL message length does not fit")
		}
		a.length = &l
	} else if len(h) != 0 {
		return nil, nil, errors.New("oms: AFL length does not fit")
	}
	return a, rest, nil
}
