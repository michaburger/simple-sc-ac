package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultsFileEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sc.toml")
	if err := os.WriteFile(path, []byte("data_dir = \"/tmp/x\"\n[bssci]\nlisten = \":1\"\nmode = \"strict\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultSC()
	err := Load(&cfg, path, []string{"SSCAC_BSSCI_LISTEN=:2", "SSCAC_EUI=00-00-00-00-00-00-00-00", "SSCAC_SCACI_IDLE_PING=30s", "SSCAC_BSSCI_SESSION_RETENTION=-1s", "PATH=x"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "/tmp/x" || cfg.BSSCI.Mode != "strict" {
		t.Fatalf("file not applied: %+v", cfg)
	}
	if cfg.BSSCI.Listen != ":2" || cfg.EUI != "00-00-00-00-00-00-00-00" || cfg.SCACI.IdlePing != 30*time.Second || cfg.BSSCI.SessionRetention != -time.Second {
		t.Fatalf("environment not applied: %+v", cfg)
	}
	if cfg.SCACI.Listen != ":17107" || cfg.BSSCI.Policy != "follow" || cfg.SCACI.SessionRetention != 48*time.Hour {
		t.Fatalf("defaults lost: %+v", cfg)
	}
}

func TestUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sc.toml")
	_ = os.WriteFile(path, []byte("[bssci]\nlisen = \":1\"\n"), 0o600)
	cfg := DefaultSC()
	if err := Load(&cfg, path, nil); err == nil || !strings.Contains(err.Error(), "lisen") {
		t.Fatalf("typo not reported: %v", err)
	}
	cfg = DefaultSC()
	if err := Load(&cfg, "", []string{"SSCAC_BSSCI_LISEN=:1"}); err == nil {
		t.Fatal("unknown environment variable not reported")
	}
	cfg = DefaultSC()
	if err := Load(&cfg, "", []string{"SSCAC_BSSCI_IDLE_PING=often"}); err == nil {
		t.Fatal("bad duration accepted")
	}
}

func TestFinish(t *testing.T) {
	c := Common{DataDir: "/d"}
	c.Finish()
	if c.SchemaDir != "/d/schemas" || c.TraceFile != "/d/trace/trace.jsonl" {
		t.Fatalf("%+v", c)
	}
}

func TestOtherProgramsVariablesAreFine(t *testing.T) {
	cfg := DefaultAC()
	if err := Load(&cfg, "", []string{"SSCAC_BSSCI_LISTEN=:1", "SSCAC_SCACI_BUFFER_MAX=3", "SSCAC_CONFIG=x"}); err != nil {
		t.Fatalf("variable of simple-sc refused by simple-ac: %v", err)
	}
	if err := Load(&cfg, "", []string{"SSCAC_BSSCI_LISEN=:1"}); err == nil {
		t.Fatal("typo accepted")
	}
}

func TestACDefaults(t *testing.T) {
	cfg := DefaultAC()
	if err := Load(&cfg, "", []string{"SSCAC_ADMIN_LISTEN=127.0.0.1:9999", "SSCAC_IDLE_PING=1m"}); err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.Listen != "127.0.0.1:9999" || cfg.IdlePing != time.Minute || cfg.DLMaxBytes != 200 {
		t.Fatalf("%+v", cfg)
	}
	if err := Load(&cfg, "", []string{"SSCAC_DL_MAX_BYTES=120"}); err != nil || cfg.DLMaxBytes != 120 {
		t.Fatalf("dl_max_bytes: %v %d", err, cfg.DLMaxBytes)
	}
	sc := DefaultSC()
	if err := Load(&sc, "", []string{"SSCAC_SCACI_BUFFER_MAX=5", "SSCAC_SCACI_LISTEN=:1"}); err != nil {
		t.Fatal(err)
	}
	if sc.SCACI.BufferMax != 5 || sc.SCACI.Listen != ":1" || sc.SCACI.BufferAge != 24*time.Hour {
		t.Fatalf("%+v", sc.SCACI)
	}
}

func TestEnumeratedValues(t *testing.T) {
	cases := []struct{ env, want string }{
		{"SSCAC_BSSCI_MODE=Strict", `[bssci] mode (SSCAC_BSSCI_MODE) is "Strict", want strict or lenient`},
		{"SSCAC_SCACI_MODE=loose", `[scaci] mode (SSCAC_SCACI_MODE) is "loose", want strict or lenient`},
		{"SSCAC_BSSCI_POLICY=highest", `[bssci] policy (SSCAC_BSSCI_POLICY) is "highest", want follow or offer-highest`},
		{"SSCAC_SCACI_POLICY=", `[scaci] policy (SSCAC_SCACI_POLICY) is "", want follow or offer-highest`},
		{"SSCAC_BSSCI_UNKNOWN_BASE_STATIONS=allow", `[bssci] unknown_base_stations (SSCAC_BSSCI_UNKNOWN_BASE_STATIONS) is "allow", want pending, accept or reject`},
		{"SSCAC_LOG_LEVEL=verbose", `log_level (SSCAC_LOG_LEVEL) is "verbose", want debug, info, warn or error`},
	}
	for _, c := range cases {
		cfg := DefaultSC()
		err := Load(&cfg, "", []string{c.env})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %s", c.env, err, c.want)
		}
	}
	for _, env := range []string{"SSCAC_BSSCI_MODE=strict", "SSCAC_SCACI_POLICY=offer-highest", "SSCAC_BSSCI_UNKNOWN_BASE_STATIONS=reject", "SSCAC_LOG_LEVEL=DEBUG"} {
		cfg := DefaultSC()
		if err := Load(&cfg, "", []string{env}); err != nil {
			t.Errorf("%s refused: %v", env, err)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "sc.toml")
	_ = os.WriteFile(path, []byte("[bssci]\nmode = \"Lenient\"\n"), 0o600)
	cfg := DefaultSC()
	if err := Load(&cfg, path, nil); err == nil || !strings.Contains(err.Error(), "[bssci] mode") {
		t.Errorf("file value not checked: %v", err)
	}
	ac := DefaultAC()
	if err := Load(&ac, "", []string{"SSCAC_LOG_LEVEL=loud"}); err == nil {
		t.Error("simple-ac log_level not checked")
	}
	st := DefaultStatus()
	if err := Load(&st, "", []string{"SSCAC_LOG_LEVEL=loud"}); err == nil {
		t.Error("simple-status log_level not checked")
	}
}
