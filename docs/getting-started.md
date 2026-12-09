# Getting started

From nothing to a first uplink, on one computer, without hardware: simple-sc, a
simple-ac connected to it, and a simulated base station in place of a real one. Takes
about ten minutes.

You need the programs from the [installation guide](installation.md), built into `bin/`.
The commands are for a Linux or macOS shell. On Windows run them in Git Bash, which comes
with [Git for Windows](https://gitforwindows.org): Windows PowerShell does not take the
`VAR=value command` form and breaks the quotes of the JSON bodies.

## 1. Start simple-sc

For this first test, let it accept any base station with a valid certificate:

```sh
SSCAC_BSSCI_UNKNOWN_BASE_STATIONS=accept ./bin/simple-sc
```

At the first start simple-sc creates the `data` folder, gives itself an EUI and a lab
certificate authority, and starts listening:

```
... "msg":"identity" ... "eui":"02-12-34-56-78-9A-BC-DE","source":"derived from a hardware MAC address"
... "msg":"lab certificate authority created" ...
... "msg":"BSSCI listening","addr":":16107","versions":["1.0.0","1.1.0"],"unknown_base_stations":"accept"
... "msg":"SCACI listening","addr":":17107","versions":["1.1.0"]
... "msg":"admin REST listening","addr":"127.0.0.1:8107"
```

Leave it running and open a second terminal in the same folder.

## 2. Connect simple-ac

simple-ac keeps your end-points and receives their uplinks. It needs its own data folder,
here `ac-data`. In a lab, three commands connect it to simple-sc: ask simple-ac for its
EUI, register it at simple-sc, which writes a bundle with address, certificates and key,
and give the bundle to simple-ac:

```sh
EUI=$(SSCAC_DATA_DIR=ac-data ./bin/simple-ac sc list | head -1 | awk '{print $NF}')
./bin/simple-sc ac add -eui $EUI -address 127.0.0.1:17107 -sc-name lab -out bundle.json
SSCAC_DATA_DIR=ac-data ./bin/simple-ac sc add bundle.json
```

Then start simple-ac and leave it running:

```sh
SSCAC_DATA_DIR=ac-data ./bin/simple-ac
```

```
... "msg":"admin REST listening","addr":"127.0.0.1:8108"
... "msg":"connected to Service Center","sc":"lab","address":"127.0.0.1:17107","version":"1.1.0"
```

The bundle holds the private key of simple-ac. That is fine on one computer. With two
computers, the key stays on the Application Center, see
[connecting an Application Center](application-center.md).

## 3. Add an end-point

Open a third terminal. An end-point is known by its EUI-64 and its network key. For a
simulated end-point, make up both. Never use the key of a real device in a test.

```sh
curl -X POST localhost:8108/api/endpoints \
  -d '{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F"}'
```

The EUI is written as eight pairs of upper case hex digits with hyphens, the key as 32
upper case hex digits. simple-ac answers with the new entry, without the key, and shows
that it registered the end-point at simple-sc:

```json
{
  "epEui": "02-00-00-00-00-00-00-01",
  "class": "a",
  ...
  "registrations": [ { "serviceCenter": "lab", "state": "registered" } ]
}
```

## 4. Simulate a base station

`sim-bs` connects like a real base station would. It takes the lab certificate authority
from `data`, gives itself a certificate, attaches the end-point and sends three uplinks:

```sh
./bin/sim-bs -ep 02-00-00-00-00-00-00-01:000102030405060708090A0B0C0D0E0F -uplinks 3
```

```
connected as 02-00-00-00-00-00-0B-01, session version 1.1.0
attached 02-00-00-00-00-00-00-01, short address DAF9, session key matches: true
uplink 02-00-00-00-00-00-00-01 packetCnt 1
uplink 02-00-00-00-00-00-00-01 packetCnt 2
uplink 02-00-00-00-00-00-00-01 packetCnt 3
```

"session key matches" means simple-sc derived the same session key as the end-point
itself, so the attachment worked.

Try BSSCI 1.0 with `-version 1.0.0`, or two base stations at once with different `-eui`
values: an uplink both receive arrives once, with both receptions.

## 5. Read the uplinks

On simple-ac:

```sh
curl "localhost:8108/api/uplinks?limit=1"
```

```json
[
  {
    "id": 3,
    "serviceCenter": "lab",
    "epEui": "02-00-00-00-00-00-00-01",
    "packetCnt": 3,
    "userData": "03ABCD",
    "baseStations": [ { "bsEui": "02-00-00-00-00-00-0B-01", "snr": 12, "rssi": -75, ... } ],
    ...
  }
]
```

simple-sc keeps them too, `curl "localhost:8107/api/uplinks?limit=1"`. And every message
that went over the wire between the base station and simple-sc:

```sh
./bin/trace-view data/trace/trace.jsonl
```

```
14:32:15.893 bssci/02-00-00-00-00-00-0B-01  <- con     0  bidi=true bsClass=a bsEui=02-00-00-00-00-00-0B-01 ...
14:32:15.894 bssci/02-00-00-00-00-00-0B-01  -> conRsp  0  scEui=02-12-34-56-78-9A-BC-DE snResume=false ...
14:32:15.896 bssci/02-00-00-00-00-00-0B-01  <- att     1  attachCnt=1 epEui=02-00-00-00-00-00-00-01 ...
14:32:15.898 bssci/02-00-00-00-00-00-0B-01  -> attRsp  1  nwkSnKey=<redacted> shAddr=56057 ...
```

Keys never appear in the trace. `ac-data/trace/trace.jsonl` holds the messages between
simple-ac and simple-sc.

## Next

- Decode the payloads into named values: [blueprints](blueprints.md), or
  [wireless M-Bus and OMS](oms.md) for meters.
- Get the uplinks over MQTT: [legacy MQTT output](legacy-mqtt.md).
- Connect a real base station: [connecting a base station](base-stations.md).
- Send a downlink: [downlinks](downlinks.md).
- Run everything in containers: [Docker Compose](compose.md).
- All settings: [configuration](configuration.md).

For anything beyond a test, leave `SSCAC_BSSCI_UNKNOWN_BASE_STATIONS` at its default
`pending` and accept each base station yourself, as described in the base station guide.
To start from scratch, stop the programs and delete `data`, `ac-data` and `bundle.json`.
