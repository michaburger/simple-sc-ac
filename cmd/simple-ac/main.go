// Command simple-ac is the mioty Application Center of simple-sc-ac.
//
//	simple-ac [-config ac.toml]              run the Application Center
//	simple-ac sc request -name lab           create key and certificate request for a Service Center
//	simple-ac sc add bundle.json             import the bundle a Service Center issued
//	simple-ac sc list                        show the configured Service Centers
//	simple-ac -version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/ac/api"
	"github.com/michaburger/simple-sc-ac/internal/ac/blueprint"
	"github.com/michaburger/simple-sc-ac/internal/ac/legacymqtt"
	"github.com/michaburger/simple-sc-ac/internal/ac/node"
	"github.com/michaburger/simple-sc-ac/internal/ac/passport"
	"github.com/michaburger/simple-sc-ac/internal/ac/store"
	"github.com/michaburger/simple-sc-ac/internal/common/app"
	"github.com/michaburger/simple-sc-ac/internal/common/buildinfo"
	"github.com/michaburger/simple-sc-ac/internal/common/config"
	"github.com/michaburger/simple-sc-ac/internal/common/identity"
	"github.com/michaburger/simple-sc-ac/internal/common/onboard"
	"github.com/michaburger/simple-sc-ac/internal/proto/trace"
	"github.com/michaburger/simple-sc-ac/schemas"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "simple-ac:", err)
		os.Exit(1)
	}
}

func loadConfig(path string) (config.AC, error) {
	cfg := config.DefaultAC()
	err := config.Load(&cfg, path, os.Environ())
	cfg.Finish()
	return cfg, err
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "sc" {
		return scCommand(args[1:])
	}
	fs := flag.NewFlagSet("simple-ac", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println("simple-ac", buildinfo.Version)
		return nil
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	env, err := app.Start("ac", &cfg.Common)
	if err != nil {
		return err
	}
	log := env.Log
	st, err := store.Open(filepath.Join(cfg.DataDir, "ac.sqlite"))
	if err != nil {
		return err
	}
	defer st.Close()
	var sink trace.Sink = trace.Discard
	if cfg.TraceFile != "-" {
		_ = os.MkdirAll(filepath.Dir(cfg.TraceFile), 0o755)
		f, err := os.OpenFile(cfg.TraceFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		sink = trace.NewJSONLines(f)
	}
	passports, err := passportReader(cfg.SchemaDir)
	if err != nil {
		return err
	}
	if cfg.Passport.AllowPlaintextKeys || cfg.Passport.AllowUnsigned {
		log.Warn("passport checks relaxed, for test and development only",
			"allow_plaintext_keys", cfg.Passport.AllowPlaintextKeys, "allow_unsigned", cfg.Passport.AllowUnsigned)
	}
	engine, err := blueprintEngine(cfg, log)
	if err != nil {
		return err
	}
	n, err := node.New(node.Config{DataDir: cfg.DataDir, ACEui: env.EUI, Schemas: env.Schemas, Store: st, Log: log, Trace: sink,
		ResponseTimeout: cfg.ResponseTimeout, IdlePing: cfg.IdlePing, SwVersion: buildinfo.Version,
		Passports: passports, AllowPlaintextKeys: cfg.Passport.AllowPlaintextKeys, AllowUnsigned: cfg.Passport.AllowUnsigned,
		Blueprints: engine, DedupWindow: cfg.DedupWindow, DLMaxBytes: cfg.DLMaxBytes})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	if cfg.Admin.Listen != "" && cfg.Admin.Listen != "-" {
		srv := &http.Server{Addr: cfg.Admin.Listen, Handler: (&api.API{Node: n, Store: st, ACEui: env.EUI}).Handler(), ReadHeaderTimeout: 5 * time.Second}
		go func() { <-ctx.Done(); _ = srv.Close() }()
		go func() {
			log.Info("admin REST listening", "addr", cfg.Admin.Listen)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	if lc := cfg.LegacyMQTT; lc.Enabled {
		if lc.ClientID == "" {
			lc.ClientID = "simple-ac-" + env.EUI.String()
		}
		out, err := legacymqtt.New(legacymqtt.Config{Broker: lc.Broker, Username: lc.Username, Password: lc.Password, ClientID: lc.ClientID,
			TopicEUI: lc.TopicEUI, AcceptRegister: lc.AcceptRegister, AcceptDownlink: lc.AcceptDownlink, Log: log.With("output", "legacy-mqtt")}, n)
		if err != nil {
			return err
		}
		n.AddOutput(out)
		go func() {
			if err := out.Run(ctx); err != nil {
				errc <- err
			}
		}()
	}
	log.Info("started", "version", buildinfo.Version, "serviceCenters", len(n.Clients()))
	go n.Run(ctx)
	select {
	case <-ctx.Done():
	case err := <-errc:
		return err
	}
	log.Info("stopped")
	return nil
}

// blueprintEngine loads the blueprint engine. A file named in the configuration has to
// load, the default file is optional.
func blueprintEngine(cfg config.AC, log *slog.Logger) (*blueprint.Engine, error) {
	file := cfg.Blueprint.Engine
	if file == "" {
		file = filepath.Join(cfg.DataDir, "blueprint", "engine.js")
		_ = os.MkdirAll(filepath.Dir(file), 0o755) // so that the file can be copied in
		if _, err := os.Stat(file); err != nil {
			log.Info("no blueprint engine, payloads are not decoded", "file", file)
			return nil, nil
		}
	}
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("blueprint engine: %w", err)
	}
	start := time.Now()
	e, err := blueprint.Load(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	log.Info("blueprint engine loaded", "file", file, "version", e.Version, "took", time.Since(start).Round(time.Millisecond).String())
	return e, nil
}

// passportReader loads the built-in passport schemas and those in the schema folder.
func passportReader(dir string) (*passport.Reader, error) {
	if _, err := os.Stat(dir); err != nil {
		return passport.NewReader(schemas.FS)
	}
	return passport.NewReader(schemas.FS, os.DirFS(dir))
}

func ownEUI(cfg config.AC) (identity.Result, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return identity.Result{}, err
	}
	return identity.Resolve("ac", cfg.EUI, cfg.DataDir)
}

func scCommand(args []string) error {
	usage := errors.New("usage: simple-ac sc request -name NAME | simple-ac sc add BUNDLE.json | simple-ac sc list | simple-ac sc remove NAME")
	if len(args) == 0 {
		return usage
	}
	fs := flag.NewFlagSet("sc", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	name := fs.String("name", "", "name for the Service Center, e.g. lab")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	cfg, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	id, err := ownEUI(cfg)
	if err != nil {
		return err
	}
	switch args[0] {
	case "request":
		if *name == "" {
			return errors.New("-name is required")
		}
		csr, err := node.Request(cfg.DataDir, *name, id.EUI)
		if err != nil {
			return err
		}
		fmt.Printf("Application Center EUI  %s\ncertificate request     %s\n\nGive the request and the EUI to the operator of the Service Center. They run\n  simple-sc ac add -eui %s -csr <request> ...\nand send you a bundle file back. Import it with\n  simple-ac sc add <bundle.json>\n", id.EUI, csr, id.EUI)
		return nil
	case "add":
		if fs.NArg() != 1 {
			return usage
		}
		b, err := node.Import(cfg.DataDir, fs.Arg(0), id.EUI)
		if err != nil {
			return err
		}
		fmt.Printf("Service Center %q added: %s, EUI %s\nStart or restart simple-ac to connect.\n", b.Name, b.Address, b.SCEui)
		return nil
	case "remove":
		if fs.NArg() != 1 {
			return usage
		}
		if err := node.RemoveFolder(cfg.DataDir, fs.Arg(0)); err != nil {
			return err
		}
		fmt.Printf("Service Center %q removed, its folder is in %s.\nRestart simple-ac, or use DELETE /api/servicecenters/%s while it runs.\n", fs.Arg(0), filepath.Join(cfg.DataDir, "sc-removed"), fs.Arg(0))
		return nil
	case "list":
		files, _ := filepath.Glob(filepath.Join(cfg.DataDir, "sc", "*", node.BundleFile))
		fmt.Printf("Application Center EUI %s\n", id.EUI)
		for _, f := range files {
			b, err := onboard.Read(f)
			if err != nil {
				fmt.Printf("  %s: %v\n", filepath.Dir(f), err)
				continue
			}
			fmt.Printf("  %-12s %-28s SC EUI %s\n", b.Name, b.Address, b.SCEui)
		}
		if len(files) == 0 {
			fmt.Println("  no Service Center yet, see: simple-ac sc request")
		}
		return nil
	}
	return usage
}
