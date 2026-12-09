// Command sim-bs is a simulated base station. It connects to a Service Center over BSSCI,
// attaches simulated end-points, sends uplinks and sends queued downlinks in the windows.
//
//	sim-bs -sc localhost:16107 -data ./data -ep 02-00-00-00-00-00-00-01:<key> -uplinks 3
//	sim-bs -ep-file endpoints.txt
//	sim-bs -ep-file endpoints.txt -uplinks 20 -interval 5s -dl-open
//	sim-bs -endpoints 1000 -rate 50 -duration 30s -ac-api http://localhost:8108
//
// -data points to the data directory of a local simple-sc: the tool then takes the lab CA
// from there and issues itself a certificate. The keys of simulated end-points are test
// keys you generate, never keys of real devices.
//
// With -endpoints, sim-bs runs a load test: it generates that many class z end-points,
// registers them pre-attached at simple-ac, sends uplinks at -rate for -duration and
// prints a summary.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/michaburger/simple-sc-ac/internal/common/app"
	"github.com/michaburger/simple-sc-ac/internal/common/idt"
	"github.com/michaburger/simple-sc-ac/internal/common/labca"
	"github.com/michaburger/simple-sc-ac/internal/sim/bs"
	"github.com/michaburger/simple-sc-ac/internal/sim/load"
)

type epList []string

func (e *epList) String() string     { return strings.Join(*e, ",") }
func (e *epList) Set(v string) error { *e = append(*e, v); return nil }

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "sim-bs:", err)
		os.Exit(1)
	}
}

func run() error {
	scAddr := flag.String("sc", "localhost:16107", "address of the Service Center")
	euiS := flag.String("eui", "02-00-00-00-00-00-0B-01", "EUI-64 of the simulated base station")
	ver := flag.String("version", "1.1.0", "BSSCI version to request")
	dataDir := flag.String("data", "data", "data directory of a local simple-sc (lab CA)")
	schemaDir := flag.String("schemas", "", "schema directory, default <data>/schemas")
	serverName := flag.String("server-name", "", "TLS server name, default the host of -sc")
	uplinks := flag.Int("uplinks", 1, "uplinks per end-point")
	interval := flag.Duration("interval", time.Second, "time between uplinks")
	detach := flag.Bool("detach", false, "detach the end-points at the end")
	dlOpen := flag.Bool("dl-open", false, "uplinks open a downlink window, queued downlinks are sent in it")
	dlExpiry := flag.Duration("dl-expiry", 5*time.Minute, "a queued downlink without a window expires after this time")
	var eps epList
	flag.Var(&eps, "ep", "simulated end-point EUI:KEY (test key, 32 hex digits), repeatable")
	epFile := flag.String("ep-file", "", "file with one EUI:KEY per line, e.g. from passport-gen")
	var lo loadOptions
	flag.IntVar(&lo.n, "endpoints", 0, "load test: number of generated class z end-points, registered pre-attached at simple-ac")
	flag.StringVar(&lo.first, "ep-first", "02-00-00-00-00-20-00-00", "load test: EUI-64 of the first generated end-point, the others count up")
	flag.StringVar(&lo.acAPI, "ac-api", "http://localhost:8108", "load test: REST interface of simple-ac that registers the end-points")
	flag.Float64Var(&lo.rate, "rate", 10, "load test: uplinks per second over all end-points")
	flag.DurationVar(&lo.duration, "duration", time.Minute, "load test: how long uplinks are sent")
	flag.IntVar(&lo.inFlight, "in-flight", 64, "load test: most uplinks waiting for the answer of the Service Center")
	flag.BoolVar(&lo.cleanup, "cleanup", false, "load test: remove the generated end-points from simple-ac at the end")
	flag.Parse()
	if lo.n > 0 && (len(eps) > 0 || *epFile != "") {
		return errors.New("-endpoints generates its own end-points, leave out -ep and -ep-file")
	}
	if *epFile != "" {
		data, err := os.ReadFile(*epFile)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				eps = append(eps, line)
			}
		}
	}

	eui, err := idt.ParseEUI64(*euiS)
	if err != nil {
		return err
	}
	if *schemaDir == "" {
		*schemaDir = filepath.Join(*dataDir, "schemas")
	}
	set, err := app.LoadSchemas(*schemaDir)
	if err != nil {
		return err
	}
	caDir := filepath.Join(*dataDir, "ca")
	ca, err := labca.Load(caDir)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no lab certificate authority in %s: start simple-sc once with this data folder, or point -data at the data folder of your simple-sc", caDir)
	}
	if err != nil {
		return err
	}
	certDir := filepath.Join(*dataDir, "ca", "issued")
	name := "sim-bs-" + eui.String()
	if _, err := os.Stat(filepath.Join(certDir, name+".pem")); os.IsNotExist(err) {
		if _, err := ca.Issue(certDir, labca.Request{Name: name, EUI: eui.String()}); err != nil {
			return err
		}
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(certDir, name+".pem"), filepath.Join(certDir, name+".key"))
	if err != nil {
		return err
	}
	sn := *serverName
	if sn == "" {
		if sn, _, err = net.SplitHostPort(*scAddr); err != nil {
			return err
		}
	}
	ctx := context.Background()
	b, err := bs.Dial(ctx, *scAddr, bs.Config{EUI: eui, Version: *ver, Bidi: true, Schemas: set, DLExpiry: *dlExpiry,
		TLS: &tls.Config{Certificates: []tls.Certificate{cert}, RootCAs: ca.Pool(), ServerName: sn}})
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer b.Close()
	fmt.Printf("connected as %s, session version %s\n", eui, b.Session)
	if lo.n > 0 {
		return runLoad(ctx, b, lo)
	}

	var sims []*bs.EndPoint
	for _, e := range eps {
		euiPart, keyPart, ok := strings.Cut(e, ":")
		if !ok {
			return fmt.Errorf("-ep %q: want EUI:KEY", e)
		}
		epEUI, err := idt.ParseEUI64(euiPart)
		if err != nil {
			return err
		}
		key, err := idt.ParseKey(keyPart)
		if err != nil {
			return err
		}
		sim := &bs.EndPoint{EUI: epEUI, NwkKey: key[:], DlOpen: *dlOpen}
		res, err := b.Attach(ctx, sim, 12, -75)
		if err != nil {
			fmt.Printf("attach %s: %v\n", epEUI, err)
			continue
		}
		fmt.Printf("attached %s, short address %s, session key matches: %v\n", epEUI, idt.ShortAddr(res.ShAddr), string(res.NwkSnKey) == string(res.Expected))
		sims = append(sims, sim)
	}
	shown := 0
	for i := 1; i <= *uplinks; i++ {
		for _, sim := range sims {
			sim.PacketCnt++
			data := []byte{byte(i), 0xAB, 0xCD}
			if err := b.Uplink(ctx, sim, sim.PacketCnt, data, 12, -75); err != nil {
				fmt.Printf("uplink %s %d: %v\n", sim.EUI, sim.PacketCnt, err)
			} else {
				fmt.Printf("uplink %s packetCnt %d\n", sim.EUI, sim.PacketCnt)
			}
			for _, d := range b.Sent()[shown:] {
				fmt.Printf("downlink %s queId %d sent after packetCnt %d: %X\n", d.EPEui, d.QueID, d.SentCnt, d.SentData)
				shown++
			}
		}
		if i < *uplinks {
			time.Sleep(*interval)
		}
	}
	if *detach {
		for _, sim := range sims {
			if err := b.Detach(ctx, sim, 12, -75); err != nil {
				fmt.Printf("detach %s: %v\n", sim.EUI, err)
			} else {
				fmt.Printf("detached %s\n", sim.EUI)
			}
		}
	}
	return b.Disconnect(ctx)
}

type loadOptions struct {
	n            int
	first, acAPI string
	rate         float64
	duration     time.Duration
	inFlight     int
	cleanup      bool
}

// runLoad registers generated end-points at simple-ac, sends uplinks at the rate and
// prints the summary.
func runLoad(ctx context.Context, b *bs.BS, o loadOptions) error {
	first, err := idt.ParseEUI64(o.first)
	if err != nil {
		return fmt.Errorf("-ep-first: %w", err)
	}
	devs, err := load.Generate(o.n, first)
	if err != nil {
		return err
	}
	last := devs[len(devs)-1].EP.EUI
	client := &http.Client{Timeout: 30 * time.Second}
	t0 := time.Now()
	if err := load.Register(ctx, client, o.acAPI, devs, 8); err != nil {
		return fmt.Errorf("register at %s: %w", o.acAPI, err)
	}
	fmt.Printf("registered %d end-points %s to %s at %s in %s\n", len(devs), first, last, o.acAPI, time.Since(t0).Round(time.Millisecond))
	fmt.Printf("sending %.1f uplinks/s for %s\n", o.rate, o.duration)
	res, err := load.Run(ctx, b, devs, load.Config{Rate: o.rate, Duration: o.duration, InFlight: o.inFlight})
	fmt.Println(res)
	if err != nil {
		return err
	}
	if o.cleanup {
		// The last uplinks are still on their way: simple-sc waits for copies from other
		// base stations before it passes an uplink on.
		time.Sleep(3 * time.Second)
		if err := load.Remove(ctx, client, o.acAPI, devs, 8); err != nil {
			return fmt.Errorf("remove at %s: %w", o.acAPI, err)
		}
		fmt.Printf("removed %d end-points\n", len(devs))
	}
	return b.Disconnect(ctx)
}
