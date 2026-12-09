// Command simple-sc is the mioty Service Center of simple-sc-ac.
//
//	simple-sc [-config sc.toml]              run the Service Center
//	simple-sc ca issue -name bs1 [-eui ...]  issue a certificate from the lab CA
//	simple-sc ac add -eui ... [-csr ...]     register an Application Center, write its bundle
//	simple-sc -version
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/app"
	"github.com/michaburger/simple-sc-ac/internal/common/buildinfo"
	"github.com/michaburger/simple-sc-ac/internal/common/config"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/labca"
	"github.com/michaburger/simple-sc-ac/internal/proto/engine"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/internal/proto/version"
	"github.com/michaburger/simple-sc-ac/internal/sc/api"
	"github.com/michaburger/simple-sc-ac/internal/sc/bssci"
	"github.com/michaburger/simple-sc-ac/internal/sc/registry"
	"github.com/michaburger/simple-sc-ac/internal/sc/scaci"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "simple-sc:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "ca" {
		return caCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "ac" {
		return acCommand(args[1:])
	}
	fs := flag.NewFlagSet("simple-sc", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println("simple-sc", buildinfo.Version)
		return nil
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	env, err := app.Start("sc", &cfg.Common)
	if err != nil {
		return err
	}
	caDir := filepath.Join(cfg.DataDir, "ca")
	ca, created, err := labca.Init(caDir, "simple-sc lab CA "+env.EUI.String())
	if err != nil {
		return err
	}
	if created {
		env.Log.Info("lab certificate authority created", "dir", caDir)
	}
	if _, err := os.Stat(filepath.Join(caDir, "sc.pem")); os.IsNotExist(err) {
		host, _ := os.Hostname()
		hosts := []string{host, "localhost", "127.0.0.1"}
		if flyApp := os.Getenv("FLY_APP_NAME"); flyApp != "" {
			hosts = append(hosts, flyApp+".fly.dev")
		}
		for _, h := range strings.Split(cfg.BSSCI.CertHosts, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hosts = append(hosts, h)
			}
		}
		if _, err := ca.Issue(caDir, labca.Request{Name: "sc", EUI: env.EUI.String(), Server: true, Hosts: hosts}); err != nil {
			return err
		}
		env.Log.Info("server certificate issued", "file", filepath.Join(caDir, "sc.pem"), "hosts", hosts)
	}
	return serve(cfg, env, caDir)
}

func serve(cfg config.SC, env *app.Env, caDir string) error {
	log := env.Log
	reg, err := registry.Open(filepath.Join(cfg.DataDir, "sc.sqlite"))
	if err != nil {
		return err
	}
	defer reg.Close()
	sink, closeTrace, err := trace.OpenFile(cfg.TraceFile)
	if err != nil {
		return err
	}
	defer closeTrace()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 3)
	var servers sync.WaitGroup // BSSCI and SCACI, waited for before the registry closes

	bsTLS, err := serverTLS(cfg.BSSCI.CertFile, cfg.BSSCI.KeyFile, cfg.BSSCI.CAFile, caDir)
	if err != nil {
		return err
	}
	// Application Centers get their certificate and the CA they trust from the lab CA
	// (simple-sc ac add), so SCACI uses the lab files also when base stations use your own.
	acTLS, err := serverTLS("", "", "", caDir)
	if err != nil {
		return err
	}
	labCA, err := labca.Load(caDir)
	if err != nil {
		log.Warn("no lab certificate authority, Application Centers cannot be added over REST", "err", err)
	}
	var ac *scaci.Server
	if len(env.Schemas.Versions(scaci.Interface)) > 0 {
		policy, err := version.ParsePolicy(cfg.SCACI.Policy)
		if err != nil {
			return err
		}
		ac, err = scaci.New(scaci.Config{
			SCEui: env.EUI, Schemas: env.Schemas, Registry: reg, Log: log.With("iface", "scaci"), Trace: sink, TLS: acTLS,
			Policy: policy, Mode: engineMode(cfg.SCACI.Mode), ResponseTimeout: cfg.SCACI.ResponseTimeout, IdlePing: cfg.SCACI.IdlePing,
			BufferAge: cfg.SCACI.BufferAge, BufferMax: cfg.SCACI.BufferMax, SessionRetention: cfg.SCACI.SessionRetention, Name: "simple-sc", SwVersion: buildinfo.Version,
		})
		if err != nil {
			return err
		}
	}

	var bs *bssci.Server
	if len(env.Schemas.Versions(bssci.Interface)) == 0 {
		log.Warn("no BSSCI schema files, the BSSCI port stays closed", "schema_dir", cfg.SchemaDir)
	} else {
		policy, err := version.ParsePolicy(cfg.BSSCI.Policy)
		if err != nil {
			return err
		}
		bs, err = bssci.New(bssci.Config{
			SCEui: env.EUI, Schemas: env.Schemas, Registry: reg, Log: log.With("iface", "bssci"), Trace: sink, TLS: bsTLS,
			Policy: policy, Mode: engineMode(cfg.BSSCI.Mode), Unknown: cfg.BSSCI.UnknownBaseStations, ResponseTimeout: cfg.BSSCI.ResponseTimeout,
			IdlePing: cfg.BSSCI.IdlePing, SessionRetention: cfg.BSSCI.SessionRetention, StatusInterval: cfg.BSSCI.StatusInterval, DedupWindow: cfg.BSSCI.DedupWindow,
			Name: "simple-sc", SwVersion: buildinfo.Version, Events: events(ac),
		})
		if err != nil {
			return err
		}
		ln, err := net.Listen("tcp", cfg.BSSCI.Listen)
		if err != nil {
			return fmt.Errorf("BSSCI listen: %w", err)
		}
		log.Info("BSSCI listening", "addr", cfg.BSSCI.Listen, "versions", env.Schemas.Versions(bssci.Interface), "unknown_base_stations", cfg.BSSCI.UnknownBaseStations)
		servers.Add(1)
		go func() { err := bs.Serve(ctx, tls.NewListener(ln, bsTLS)); servers.Done(); errc <- err }()
	}
	if ac != nil {
		ac.SetBSSCI(bs)
		ln, err := net.Listen("tcp", cfg.SCACI.Listen)
		if err != nil {
			return fmt.Errorf("SCACI listen: %w", err)
		}
		log.Info("SCACI listening", "addr", cfg.SCACI.Listen, "versions", env.Schemas.Versions(scaci.Interface))
		servers.Add(1)
		go func() { err := ac.Serve(ctx, tls.NewListener(ln, acTLS)); servers.Done(); errc <- err }()
	}
	if cfg.Admin.Listen != "" && cfg.Admin.Listen != "-" {
		srv := &http.Server{Addr: cfg.Admin.Listen, Handler: (&api.API{Reg: reg, BSSCI: bs, SCACI: ac, SCEui: env.EUI, CA: labCA}).Handler(), ReadHeaderTimeout: 5 * time.Second}
		go func() { <-ctx.Done(); _ = srv.Close() }()
		go func() {
			log.Info("admin REST listening", "addr", cfg.Admin.Listen)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	log.Info("started", "version", buildinfo.Version)
	var err2 error
	select {
	case <-ctx.Done():
	case err2 = <-errc:
	}
	// End the sessions and wait until they are written as retained sessions, so that base
	// stations and Application Centers can resume after the restart.
	stop()
	done := make(chan struct{})
	go func() { servers.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		log.Warn("sessions did not end within 10 s, not all of them can resume")
	}
	if err2 != nil {
		return err2
	}
	log.Info("stopped")
	return nil
}

// serverTLS uses the given files, or the lab CA and server certificate where they are
// empty.
func serverTLS(cert, key, ca, caDir string) (*tls.Config, error) {
	if cert == "" {
		cert, key = filepath.Join(caDir, "sc.pem"), filepath.Join(caDir, "sc.key")
	}
	if ca == "" {
		ca = filepath.Join(caDir, labca.CACert)
	}
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("server certificate: %w", err)
	}
	caPEM, err := os.ReadFile(ca)
	if err != nil {
		return nil, fmt.Errorf("client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("client CA: no certificate in %s", ca)
	}
	return &tls.Config{Certificates: []tls.Certificate{pair}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}, nil
}

// events passes BSSCI events to the SCACI side, or nowhere without SCACI.
func events(ac *scaci.Server) bssci.Events {
	if ac == nil {
		return nil
	}
	return ac
}

func acCommand(args []string) error {
	if len(args) == 0 || args[0] != "add" {
		return errors.New("usage: simple-sc ac add -eui EUI -address HOST:PORT [-csr FILE] [-name NAME] [-out bundle.json]")
	}
	fs := flag.NewFlagSet("ac add", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	eui := fs.String("eui", "", "EUI-64 of the Application Center")
	csrFile := fs.String("csr", "", "certificate request from 'simple-ac sc request'; without it the key is created here (lab only)")
	address := fs.String("address", "", "host:port where the Application Center reaches SCACI, e.g. sc.example.org:17107")
	serverName := fs.String("server-name", "", "name in the server certificate, default the host of -address")
	scName := fs.String("sc-name", "sc", "name of this Service Center on the Application Center")
	acName := fs.String("name", "", "name of the Application Center, for your overview")
	out := fs.String("out", "", "bundle file, default <data_dir>/ac/<eui>.json")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *eui == "" || *address == "" {
		return errors.New("-eui and -address are required")
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	env, err := app.Start("sc", &cfg.Common)
	if err != nil {
		return err
	}
	reg, err := registry.Open(filepath.Join(cfg.DataDir, "sc.sqlite"))
	if err != nil {
		return err
	}
	defer reg.Close()
	ca, _, err := labca.Init(filepath.Join(cfg.DataDir, "ca"), "simple-sc lab CA "+env.EUI.String())
	if err != nil {
		return err
	}
	var csr []byte
	if *csrFile != "" {
		if csr, err = os.ReadFile(*csrFile); err != nil {
			return err
		}
	}
	b, err := scaci.Enroll(reg, ca, env.EUI, scaci.EnrollRequest{Name: *scName, ACEui: *eui, ACName: *acName, Address: *address, ServerName: *serverName, CSR: csr})
	if err != nil {
		return err
	}
	file := *out
	if file == "" {
		file = filepath.Join(cfg.DataDir, "ac", *eui+".json")
	}
	if err := b.Write(file); err != nil {
		return err
	}
	fmt.Printf("Application Center %s registered.\nbundle %s\n", *eui, file)
	if b.Key != "" {
		fmt.Println("The bundle contains the private key of the Application Center (no -csr given).")
		fmt.Println("Fine in a lab, otherwise use 'simple-ac sc request' and -csr. Keep the file private.")
	}
	fmt.Println("On the Application Center: simple-ac sc add <bundle>")
	return nil
}

// engineMode maps the mode setting, which config.Load checked, to the engine mode.
func engineMode(s string) engine.Mode {
	if s == "lenient" {
		return engine.Lenient
	}
	return engine.Strict
}

func loadConfig(path string) (config.SC, error) {
	cfg := config.DefaultSC()
	err := config.Load(&cfg, path, os.Environ())
	return cfg, err
}

func caCommand(args []string) error {
	if len(args) == 0 || args[0] != "issue" {
		return errors.New("usage: simple-sc ca issue -name NAME [-eui EUI] [-server -host H,...] [-out DIR]")
	}
	fs := flag.NewFlagSet("ca issue", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	name := fs.String("name", "", "certificate name, e.g. bs-1 or ac-lab")
	eui := fs.String("eui", "", "EUI-64 of the peer, e.g. 70-B3-D5-00-00-00-00-01")
	server := fs.Bool("server", false, "server certificate instead of client certificate")
	hosts := fs.String("host", "", "comma separated host names or addresses (server certificates)")
	out := fs.String("out", "", "output directory, default <data_dir>/ca/issued")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *eui != "" {
		if _, err := idt.ParseEUI64(*eui); err != nil {
			return err
		}
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	cfg.Finish()
	caDir := filepath.Join(cfg.DataDir, "ca")
	ca, _, err := labca.Init(caDir, "simple-sc lab CA")
	if err != nil {
		return err
	}
	dir := *out
	if dir == "" {
		dir = filepath.Join(caDir, "issued")
	}
	var hl []string
	if *hosts != "" {
		hl = strings.Split(*hosts, ",")
	}
	fp, err := ca.Issue(dir, labca.Request{Name: *name, EUI: *eui, Server: *server, Hosts: hl})
	if err != nil {
		return err
	}
	fmt.Printf("certificate %s\nkey         %s\nCA          %s\nfingerprint %s\n",
		filepath.Join(dir, *name+".pem"), filepath.Join(dir, *name+".key"), filepath.Join(caDir, labca.CACert), fp)
	return nil
}
