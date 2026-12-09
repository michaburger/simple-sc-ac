// Package config loads the configuration of simple-sc, simple-ac and simple-status: built-in defaults,
// then an optional TOML file, then environment variables. Every key can be set by an
// environment variable SSCAC_<SECTION>_<KEY> in upper case, e.g. SSCAC_BSSCI_LISTEN for
// [bssci] listen. Top level keys use SSCAC_<KEY>.
package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// EnvPrefix of all environment variables.
const EnvPrefix = "SSCAC"

// Common settings of every program.
type Common struct {
	DataDir   string `toml:"data_dir"`   // all state, default /data in containers, ./data otherwise
	SchemaDir string `toml:"schema_dir"` // interface schema files, default <data_dir>/schemas
	EUI       string `toml:"eui"`        // own EUI-64, empty: derive
	LogLevel  string `toml:"log_level"`  // debug, info, warn, error
	TraceFile string `toml:"trace_file"` // JSON lines, empty: <data_dir>/trace/trace.jsonl, "-" off
}

// Listener of an interface.
type Listener struct {
	Listen          string        `toml:"listen"`
	Policy          string        `toml:"policy"` // version arbitration: follow, offer-highest
	Mode            string        `toml:"mode"`   // strict, lenient
	ResponseTimeout time.Duration `toml:"response_timeout"`
	IdlePing        time.Duration `toml:"idle_ping"`
	// SessionRetention is how long a lost session is kept for a resume, negative is off.
	SessionRetention time.Duration `toml:"session_retention"`
}

// BSSCIOptions are the base station settings of simple-sc.
type BSSCIOptions struct {
	Listener
	// UnknownBaseStations: reject, pending (default) or accept, see docs/base-stations.md.
	UnknownBaseStations string        `toml:"unknown_base_stations"`
	DedupWindow         time.Duration `toml:"dedup_window"`
	StatusInterval      time.Duration `toml:"status_interval"`
	// TLS files, default: the lab CA and server certificate under <data_dir>/ca.
	CertFile string `toml:"cert_file"`
	KeyFile  string `toml:"key_file"`
	CAFile   string `toml:"ca_file"`
	// CertHosts are extra host names or addresses for the lab server certificate,
	// comma separated. On fly.io <app>.fly.dev is added by itself.
	CertHosts string `toml:"cert_hosts"`
}

// Admin is the local REST interface.
type Admin struct {
	Listen string `toml:"listen"`
}

// SCACIOptions are the Application Center settings of simple-sc.
type SCACIOptions struct {
	Listener
	// Uplinks for an AC that is not connected are kept this long, and at most this many.
	BufferAge time.Duration `toml:"buffer_age"`
	BufferMax int           `toml:"buffer_max"`
}

// SC is the configuration of simple-sc.
type SC struct {
	Common
	BSSCI BSSCIOptions `toml:"bssci"`
	SCACI SCACIOptions `toml:"scaci"`
	Admin Admin        `toml:"admin"`
}

// AC is the configuration of simple-ac. The Service Centers come from the enrollment
// bundles in <data_dir>/sc, see "simple-ac sc add".
type AC struct {
	Common
	ResponseTimeout time.Duration `toml:"response_timeout"`
	IdlePing        time.Duration `toml:"idle_ping"`
	// DedupWindow is how long an uplink of an end-point registered at several Service
	// Centers waits for the same uplink from the others.
	DedupWindow time.Duration `toml:"dedup_window"`
	// DLMaxBytes is the largest downlink user data simple-ac takes, in bytes. Larger ones
	// are refused before they reach the Service Center. 200 is the limit of common base
	// stations.
	DLMaxBytes int        `toml:"dl_max_bytes"`
	Admin      Admin      `toml:"admin"`
	Passport   Passport   `toml:"passport"`
	Blueprint  Blueprint  `toml:"blueprint"`
	LegacyMQTT LegacyMQTT `toml:"legacy_mqtt"`
}

// LegacyMQTT is the optional MQTT output in the form of the earlier Fraunhofer
// Application Center.
type LegacyMQTT struct {
	Enabled  bool   `toml:"enabled"`
	Broker   string `toml:"broker"` // mqtt://host:1883 or tls://host:8883
	Username string `toml:"username"`
	Password string `toml:"password"`
	ClientID string `toml:"client_id"` // empty: simple-ac-<EUI>
	// TopicEUI is the AC EUI in the topics, 00-00-00-00-00-00-00-00 as the earlier AC.
	TopicEUI       string `toml:"topic_eui"`
	AcceptRegister bool   `toml:"accept_register"`
	AcceptDownlink bool   `toml:"accept_downlink"`
}

// Blueprint are the payload decoding settings of simple-ac.
type Blueprint struct {
	// Engine is the JavaScript file of the blueprint engine. Empty: <data_dir>/blueprint/engine.js
	// if it exists, otherwise no decoding.
	Engine string `toml:"engine"`
}

// Passport are the settings for End-Point Passport imports of simple-ac. Both relax what
// the specification requires and are meant for test and development.
type Passport struct {
	// AllowPlaintextKeys accepts nwkKey and appKey in clear instead of encKeys.
	AllowPlaintextKeys bool `toml:"allow_plaintext_keys"`
	// AllowUnsigned accepts a cleartext passport document without signatures.
	AllowUnsigned bool `toml:"allow_unsigned"`
}

// Status is the configuration of simple-status, the read-only status page.
type Status struct {
	Common
	Status StatusOptions `toml:"status"`
}

// StatusOptions are the settings of the status page.
type StatusOptions struct {
	Listen   string `toml:"listen"`
	Username string `toml:"username"`
	// Password of the login. Empty: made on first start, kept in <data_dir>/status/password
	// and written to the log once.
	Password string `toml:"password"`
	// SCURL and ACURL are the REST interfaces shown, empty: that tab is hidden.
	SCURL string `toml:"sc_url"`
	ACURL string `toml:"ac_url"`
	// AdminListen is an optional second address that passes every request on to the REST
	// interfaces, writes included, behind the same login. Empty: off. Never make it public.
	AdminListen string `toml:"admin_listen"`
}

// DefaultStatus returns the defaults of simple-status.
func DefaultStatus() Status {
	return Status{Common: Common{LogLevel: "info"}, Status: StatusOptions{Listen: ":8080", Username: "admin",
		SCURL: "http://127.0.0.1:8107", ACURL: "http://127.0.0.1:8108"}}
}

// DefaultDataDir is /data inside a container (marked by /.dockerenv or the balena
// variables), ./data otherwise.
func DefaultDataDir() string {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "/data"
	}
	if os.Getenv("BALENA") != "" || os.Getenv("BALENA_DEVICE_UUID") != "" || os.Getenv("FLY_APP_NAME") != "" {
		return "/data"
	}
	return "data"
}

// DefaultSC returns the defaults of simple-sc. Ports 16107 and 17107 as the Fraunhofer
// Service Center.
func DefaultSC() SC {
	return SC{
		Common: Common{LogLevel: "info"},
		BSSCI: BSSCIOptions{
			Listener:            Listener{Listen: ":16107", Policy: "follow", Mode: "lenient", ResponseTimeout: 5 * time.Second, IdlePing: 10 * time.Second, SessionRetention: 48 * time.Hour},
			UnknownBaseStations: "pending", DedupWindow: 500 * time.Millisecond, StatusInterval: 60 * time.Second,
		},
		Admin: Admin{Listen: "127.0.0.1:8107"},
		SCACI: SCACIOptions{
			Listener:  Listener{Listen: ":17107", Policy: "follow", Mode: "strict", ResponseTimeout: 5 * time.Second, IdlePing: 10 * time.Second, SessionRetention: 48 * time.Hour},
			BufferAge: 24 * time.Hour, BufferMax: 10000,
		},
	}
}

// DefaultAC returns the defaults of simple-ac.
func DefaultAC() AC {
	return AC{Common: Common{LogLevel: "info"}, ResponseTimeout: 5 * time.Second, IdlePing: 10 * time.Second, DedupWindow: 500 * time.Millisecond, DLMaxBytes: 200, Admin: Admin{Listen: "127.0.0.1:8108"},
		LegacyMQTT: LegacyMQTT{Broker: "mqtt://localhost:1883", TopicEUI: "00-00-00-00-00-00-00-00", AcceptRegister: true, AcceptDownlink: true}}
}

// Load fills cfg (holding the defaults) from the file at path, if path is not empty, and
// then from the environment. A missing file named explicitly is an error. Unknown keys in
// the file and values outside their list are errors, so that typos do not go unnoticed.
func Load(cfg any, path string, environ []string) error {
	if path != "" {
		md, err := toml.DecodeFile(path, cfg)
		if err != nil {
			return fmt.Errorf("config: %w", err)
		}
		if und := md.Undecoded(); len(und) > 0 {
			keys := make([]string, len(und))
			for i, k := range und {
				keys[i] = k.String()
			}
			return fmt.Errorf("config: unknown keys in %s: %s", path, strings.Join(keys, ", "))
		}
	}
	env := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(k, EnvPrefix+"_") {
			env[k] = v
		}
	}
	used := map[string]bool{}
	if err := applyEnv(reflect.ValueOf(cfg).Elem(), EnvPrefix, env, used); err != nil {
		return err
	}
	// Variables of the other program are fine: both may run in one shell or share an
	// environment file. Only names that neither program knows are typos.
	known := map[string]bool{}
	sc, ac, st := DefaultSC(), DefaultAC(), DefaultStatus()
	collectNames(reflect.ValueOf(&sc).Elem(), EnvPrefix, known)
	collectNames(reflect.ValueOf(&ac).Elem(), EnvPrefix, known)
	collectNames(reflect.ValueOf(&st).Elem(), EnvPrefix, known)
	known[EnvPrefix+"_CONFIG"] = true
	var unknown []string
	for k := range env {
		if !used[k] && !known[k] {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("config: unknown environment variables: %s", strings.Join(unknown, ", "))
	}
	if v, ok := cfg.(interface{ Validate() error }); ok {
		return v.Validate()
	}
	return nil
}

// oneOf checks a setting that takes one of a list of values. section is empty for a top
// level key.
func oneOf(section, key, value string, valid ...string) error {
	if slices.Contains(valid, value) {
		return nil
	}
	name, env := key, EnvPrefix+"_"+strings.ToUpper(key)
	if section != "" {
		name, env = "["+section+"] "+key, EnvPrefix+"_"+strings.ToUpper(section)+"_"+strings.ToUpper(key)
	}
	want := strings.Join(valid[:len(valid)-1], ", ") + " or " + valid[len(valid)-1]
	return fmt.Errorf("config: %s (%s) is %q, want %s", name, env, value, want)
}

// Validate checks the settings that take one of a list of values.
func (c Common) Validate() error {
	return oneOf("", "log_level", strings.ToLower(c.LogLevel), "debug", "info", "warn", "error")
}

func (l Listener) validate(section string) error {
	return errors.Join(
		oneOf(section, "policy", l.Policy, "follow", "offer-highest"),
		oneOf(section, "mode", l.Mode, "strict", "lenient"))
}

// Validate checks the settings that take one of a list of values.
func (c SC) Validate() error {
	return errors.Join(c.Common.Validate(),
		c.BSSCI.validate("bssci"),
		oneOf("bssci", "unknown_base_stations", c.BSSCI.UnknownBaseStations, "pending", "accept", "reject"),
		c.SCACI.validate("scaci"))
}

var durationType = reflect.TypeOf(time.Duration(0))

func applyEnv(v reflect.Value, prefix string, env map[string]string, used map[string]bool) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := v.Field(i)
		if f.Anonymous { // embedded Common: same prefix
			if err := applyEnv(fv, prefix, env, used); err != nil {
				return err
			}
			continue
		}
		tag := strings.Split(f.Tag.Get("toml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		name := prefix + "_" + strings.ToUpper(tag)
		if fv.Kind() == reflect.Struct && fv.Type() != durationType {
			if err := applyEnv(fv, name, env, used); err != nil {
				return err
			}
			continue
		}
		raw, ok := env[name]
		if !ok {
			continue
		}
		used[name] = true
		if err := setValue(fv, raw); err != nil {
			return fmt.Errorf("config: %s: %w", name, err)
		}
	}
	return nil
}

func collectNames(v reflect.Value, prefix string, out map[string]bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f, fv := t.Field(i), v.Field(i)
		if f.Anonymous {
			collectNames(fv, prefix, out)
			continue
		}
		tag := strings.Split(f.Tag.Get("toml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		name := prefix + "_" + strings.ToUpper(tag)
		if fv.Kind() == reflect.Struct && fv.Type() != durationType {
			collectNames(fv, name, out)
			continue
		}
		out[name] = true
	}
}

func setValue(fv reflect.Value, raw string) error {
	switch {
	case fv.Type() == durationType:
		d, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		fv.SetInt(int64(d))
	case fv.Kind() == reflect.String:
		fv.SetString(raw)
	case fv.Kind() == reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case fv.Kind() == reflect.Int:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return err
		}
		fv.SetInt(int64(n))
	default:
		return errors.New("cannot be set by an environment variable, use the configuration file")
	}
	return nil
}

// Finish fills derived defaults of the common part.
func (c *Common) Finish() {
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir()
	}
	if c.SchemaDir == "" {
		c.SchemaDir = c.DataDir + "/schemas"
	}
	if c.TraceFile == "" {
		c.TraceFile = c.DataDir + "/trace/trace.jsonl"
	}
}
