# Tools

## sim-bs, a simulated base station

`sim-bs` connects to simple-sc like a real base station. It attaches simulated
end-points with real signatures and sends uplinks, so you can try simple-sc, or test your
own changes, without hardware.

```sh
./bin/sim-bs -ep 02-00-00-00-00-00-00-01:000102030405060708090A0B0C0D0E0F -uplinks 3
```

| Option | Default | Meaning |
|---|---|---|
| `-sc` | `localhost:16107` | Address of simple-sc |
| `-server-name` | host of `-sc` | Name to check in the server certificate |
| `-data` | `data` | Data folder of a simple-sc: `sim-bs` takes the CA from there and issues itself a certificate. Without a CA in `<data>/ca` it does not start |
| `-schemas` | `<data>/schemas` | Schema files that replace or add to the built-in ones |
| `-eui` | `02-00-00-00-00-00-0B-01` | EUI-64 of the simulated base station |
| `-version` | `1.1.0` | BSSCI version to ask for. Use `1.0.0` to behave like today's real base stations, 1.1 is experimental |
| `-ep` | | Simulated end-point as `EUI:KEY`, repeat for several |
| `-ep-file` | | File with one `EUI:KEY` per line, e.g. from `passport-gen` |
| `-uplinks` | `1` | Uplinks per end-point |
| `-interval` | `1s` | Time between uplinks |
| `-detach` | off | Detach the end-points at the end |
| `-dl-open` | off | Uplinks open a downlink window, queued [downlinks](downlinks.md) are sent in it |
| `-dl-expiry` | `5m` | A queued downlink without a window expires after this time |

Add the end-points first, with the same EUI and key: on simple-ac, which registers them
at simple-sc, as in [getting started](getting-started.md), or on simple-sc directly when
you run it without an Application Center. Use keys you make up, never the key of a real
device.

Things to try:

- `-version 1.0.0`, to see a BSSCI 1.0 session.
- Two `sim-bs` with different `-eui` at the same time: an uplink both send is stored once.
- `-version 2.0.0`: simple-sc refuses the version.
- `-dl-open` with a few uplinks, and queue a downlink at simple-ac meanwhile.
- With the default `pending` mode, a new `-eui` gets no attach until you accept it.

### Load test

With `-endpoints`, `sim-bs` measures how many uplinks your simple-sc and simple-ac take.
It generates that many class z end-points with fresh random keys, adds them to simple-ac
over its REST interface as pre-attached end-points (simple-ac registers them at
simple-sc), then sends uplinks of all of them in turn at a fixed rate.

```sh
./bin/sim-bs -endpoints 1000 -rate 50 -duration 30s -ac-api http://localhost:8108 -cleanup
```

At the end it prints a summary like this:

```text
registered 1000 end-points 02-00-00-00-00-20-00-00 to 02-00-00-00-00-20-03-E7 at http://localhost:8108 in 1.4s
sending 50.0 uplinks/s for 30s
sent 1500, accepted 1500, errors 0, 50.0 uplinks/s over 29.981s, Service Center answer p50 740µs p95 1.72ms p99 2.53ms max 29.77ms
```

"Accepted" counts the uplinks simple-sc answered without error. The answer time is the
time from sending an uplink to the answer of simple-sc, before simple-sc passes the uplink
on to simple-ac. To see that every uplink reached simple-ac, compare the counter
`uplinks_delivered` in `GET /api/usage` of simple-sc before and after the run.

| Option | Default | Meaning |
|---|---|---|
| `-endpoints` | `0` | Number of generated end-points. 0: no load test, the end-points come from `-ep` and `-ep-file` |
| `-ep-first` | `02-00-00-00-00-20-00-00` | EUI-64 of the first generated end-point, the others count up |
| `-ac-api` | `http://localhost:8108` | REST interface of the simple-ac that adds the end-points |
| `-rate` | `10` | Uplinks per second, over all end-points |
| `-duration` | `1m` | How long uplinks are sent |
| `-in-flight` | `64` | Most uplinks waiting for the answer of simple-sc. When it is reached, `sim-bs` falls behind the rate |
| `-cleanup` | off | Remove the generated end-points from simple-ac at the end, 3 seconds after the last uplink |

The end-points stay in simple-ac and simple-sc unless you give `-cleanup`. Choose an
`-ep-first` range that none of your real end-points use. A run in one process, without
network, is in the repository as a Go test:

```sh
SSCAC_LOAD=1 go test ./internal/e2e -run TestLoad -v
```

It takes `SSCAC_LOAD_ENDPOINTS` (default 1000), `SSCAC_LOAD_RATE` (50),
`SSCAC_LOAD_SECONDS` (30) and `SSCAC_LOAD_BSSCI` (`1.1.0`), and prints how many uplinks
reached simple-ac, how long they took, and how much the two database files grew.

## passport-gen, test passport files

`passport-gen` makes [End-Point Passport](passports.md) files like a manufacturer
delivers them: one signed record per end-point, keys encrypted for your simple-ac. Each
end-point gets fresh random keys. It also writes the end-points as `EUI:KEY` lines, so
`sim-bs` can play them.

```sh
curl -X POST localhost:8108/api/passportkeys -d '{"kid":"ac-1"}'
curl -o ac-1.pem localhost:8108/api/passportkeys/ac-1/public
./bin/passport-gen -enc-key ac-1.pem -kid ac-1 -n 3 -invalid
curl --data-binary @manufacturer.pub.pem "localhost:8108/api/manufacturers?name=test"
curl --data-binary @passports.json "localhost:8108/api/passports?name=passports.json"
./bin/sim-bs -ep-file endpoints.txt -uplinks 3
```

The first run creates `manufacturer.key`, the signing key, and `manufacturer.pub.pem`,
which you add to simple-ac once. `passport-gen` prints what simple-ac should say about
each record.

| Option | Default | Meaning |
|---|---|---|
| `-n` | `3` | Number of good end-points |
| `-eui` | `02-00-00-00-00-00-10-01` | EUI of the first end-point, the others count up |
| `-class` | `a` | `z`, `a`, `b` or `c` |
| `-profile` | `eu1` | Profile of the end-points |
| `-descriptor` | `test.sensor` | Protocol descriptor |
| `-enc-key`, `-kid` | | RSA public key of simple-ac and its `kid` |
| `-psk`, `-kid` | | A shared AES key, 64 hex digits, instead of `-enc-key` |
| `-plain` | off | Keys in clear, simple-ac needs `allow_plaintext_keys` |
| `-unsigned` | off | One document without signatures, simple-ac needs `allow_unsigned` |
| `-invalid` | off | Add records with one flaw each, which simple-ac has to refuse |
| `-signing-key` | `manufacturer.key` | Signing key, created if missing |
| `-iat` | now | Signing time, RFC 3339 |
| `-out` | `passports.json` | The passport file |
| `-keys` | `endpoints.txt` | `EUI:KEY` lines of the good end-points |

## trace-view, the message trace

simple-sc writes every message it sends and receives to `data/trace/trace.jsonl`, one
JSON object per line, with keys replaced by `<redacted>`. `trace-view` prints it so you
can read it:

```sh
./bin/trace-view data/trace/trace.jsonl
```

| Option | Meaning |
|---|---|
| `-f` | Follow the file, like `tail -f` |
| `-conn TEXT` | Only connections whose name contains TEXT, e.g. a base station EUI |
| `-cmd TEXT` | Only commands starting with TEXT, e.g. `att` for attach messages |
| `-full` | Every field, not shortened |

```sh
./bin/trace-view -f -cmd att data/trace/trace.jsonl
```

`<-` is a message simple-sc received, `->` one it sent. A line with `finding:` below it
is a message that did not match its schema exactly: useful when a base station behaves
differently from what you expect.
