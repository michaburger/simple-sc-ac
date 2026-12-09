// Command simple-status serves the read-only status page of simple-sc and simple-ac.
//
//	simple-status [-config status.toml]
//	simple-status -version
//
// It shows what the REST interfaces of both programs return, behind a login, and passes
// only GET requests on to them. With admin_listen set, a second port passes every request
// on, writes included, after the same login.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/app"
	"github.com/michaburger/simple-sc-ac/internal/common/buildinfo"
	"github.com/michaburger/simple-sc-ac/internal/common/config"
	"github.com/michaburger/simple-sc-ac/internal/status"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "simple-status:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("simple-status", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("SSCAC_CONFIG"), "configuration file (TOML), optional")
	showVersion := fs.Bool("version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Println("simple-status", buildinfo.Version)
		return nil
	}
	cfg := config.DefaultStatus()
	if err := config.Load(&cfg, *cfgPath, os.Environ()); err != nil {
		return err
	}
	cfg.Finish()
	log, err := app.NewLogger(cfg.LogLevel)
	if err != nil {
		return err
	}
	log = log.With("program", "simple-status")
	o := cfg.Status
	pw, created, err := status.Password(o.Password, filepath.Join(cfg.DataDir, "status"))
	if err != nil {
		return fmt.Errorf("password: %w", err)
	}
	if created {
		// Written once, when it is made. Set SSCAC_STATUS_PASSWORD to choose your own.
		log.Warn("status page password created, set SSCAC_STATUS_PASSWORD to choose your own",
			"username", o.Username, "password", pw, "file", filepath.Join(cfg.DataDir, "status", "password"))
	}
	h := status.Handler(status.Config{Username: o.Username, Password: pw, SCURL: o.SCURL, ACURL: o.ACURL, Version: buildinfo.Version, Log: log})
	srv := &http.Server{Addr: o.Listen, Handler: h, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 30 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); _ = srv.Close() }()
	errc := make(chan error, 2)
	if o.AdminListen != "" {
		ah := status.AdminHandler(status.Config{Username: o.Username, Password: pw, SCURL: o.SCURL, ACURL: o.ACURL, Log: log})
		asrv := &http.Server{Addr: o.AdminListen, Handler: ah, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 60 * time.Second}
		go func() { <-ctx.Done(); _ = asrv.Close() }()
		go func() {
			log.Warn("admin pass-through listening, writes allowed: keep this port private", "addr", o.AdminListen)
			if err := asrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}
	log.Info("started", "version", buildinfo.Version, "addr", o.Listen, "sc", o.SCURL, "ac", o.ACURL)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
	}()
	select {
	case <-ctx.Done():
	case err := <-errc:
		return err
	}
	log.Info("stopped")
	return nil
}
