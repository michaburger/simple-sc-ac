# REST interface

Both programs have a small REST interface for administration: simple-sc on
`127.0.0.1:8107`, simple-ac on `127.0.0.1:8108`. They have no authentication: keep them
on your own computer or a private network.

All answers are JSON with `Content-Type: application/json; charset=utf-8`. An empty list
is `[]`, never `null`, also inside an object. Identifiers use their text form: EUI-64 as
`70-B3-D5-...`, short addresses as 4 upper case hex digits, e.g. `"shAddr": "1A2B"`.

- [simple-sc](#simple-sc)
- [simple-ac](#simple-ac)

## simple-sc

| Method and path | What it does |
|---|---|
| `GET /api/status` | Version, EUI, connected base stations (with `eqSnrConstant`), number of end-points, uplinks of unknown EUIs dropped since the start (`uplinksDroppedUnknown`) |
| `GET /api/basestations` | All base stations with state, last status and `eqSnrConstant`, see [base station diagnostics](#base-station-diagnostics) |
| `POST /api/basestations/{eui}/accept` | Accept a pending base station |
| `POST /api/basestations/{eui}/disable` | Lock a base station out and close its connection |
| `DELETE /api/basestations/{eui}` | Remove a base station, it counts as unknown when it comes back |
| `GET /api/endpoints` | All end-points, without keys |
| `POST /api/endpoints` | Add or replace an end-point |
| `GET /api/endpoints/{eui}` | One end-point |
| `DELETE /api/endpoints/{eui}` | Remove an end-point and detach it at all base stations |
| `POST /api/endpoints/{eui}/reset-packet-counter` | Accept the next uplink whatever its packet counter, see [packet counter reset](#packet-counter-reset) |
| `GET /api/uplinks?ep={eui}&limit={n}` | The newest uplinks, of all end-points or of one, default 50 |
| `GET /api/downlinks?ep={eui}&limit={n}` | The newest downlinks, with the queue IDs of the AC and of the base station, refused ones included, see [downlinks](downlinks.md#at-the-service-center) |
| `POST /api/endpoints/{eui}/dlrxstatus?bs={eui}` | Ask the end-point for its downlink reception status, see [downlinks](downlinks.md#acknowledgements-and-reception-reports) |
| `GET /api/applicationcenters` | Registered Application Centers, connected or not |
| `POST /api/applicationcenters` | Register an Application Center and get its bundle, see [onboarding over REST](application-center.md#onboarding-over-rest) |
| `POST /api/applicationcenters/{eui}/disable` | Lock an Application Center out and close its connection |
| `POST /api/applicationcenters/{eui}/enable` | Let it connect again |
| `DELETE /api/applicationcenters/{eui}` | Remove an Application Center that has no end-points left |
| `GET /api/usage?days={n}` | Usage counters per Application Center and day, default 7 days |

With an Application Center, add end-points there. The end-point endpoints of simple-sc
are for running it alone.

### Base station diagnostics

`GET /api/basestations` and the connected base stations in `GET /api/status` carry:

| Field | Meaning |
|---|---|
| `eqSnrConstant` | `true` when the last 20 receptions of the base station, from at least three end-points, all carried the same `eqSnr`. That `eqSnr` does not tell the link quality, use `snr` and `rssi`. Cleared by the first reception with another value. Kept in memory, `false` after a restart |

The values themselves are stored and forwarded unchanged, see
[reception values](base-stations.md#reception-values).

### Adding an end-point

```sh
curl -X POST localhost:8107/api/endpoints -d '{
  "epEui": "02-00-00-00-00-00-00-01",
  "nwkKey": "000102030405060708090A0B0C0D0E0F",
  "class": "a"
}'
```

| Field | Required | Meaning |
|---|---|---|
| `epEui` | yes | EUI-64 of the end-point, `70-B3-D5-...` form, upper case |
| `nwkKey` | yes | Network key, 32 upper case hex digits |
| `class` | no | `z` (unidirectional), `a` (default), `b` or `c` |
| `preAttach` | no | `true` for an end-point that does not attach over the air |
| `shAddr` | with `preAttach` | Short address, 4 upper case hex digits, e.g. `1A2B` |
| `attachCnt`, `packetCnt` | no | Counters to start from, for a device that was used before |

The answer is the stored entry. Keys are never returned.

### End-point diagnostics

`GET /api/endpoints` and `GET /api/endpoints/{eui}` also show why the SC does not hear an
end-point or drops its uplinks:

| Field | Meaning |
|---|---|
| `uplinksDroppedDetached` | Uplinks dropped because the end-point was not attached. An end-point that thinks it is still attached shows up here |
| `uplinksDroppedReplay` | Uplinks dropped because the packet counter was not above `lastPacketCnt` |
| `attPrpAt` | When a base station last confirmed the attachment the SC sent it (`attPrp`), ns since 1970 UTC, 0 = never |
| `lastUplinkAt` | When the SC last stored an uplink of the end-point, SC clock, 0 = never |

A dropped uplink counts once, however many base stations received it. An `attPrpAt` later
than `lastUplinkAt` means the base stations know the end-point but nothing arrived since:
check the EUI, the key and the short address in the device. The status page shows this as
"No uplink since attPrp". Uplinks of an EUI the SC does not know are counted in
`uplinksDroppedUnknown` of `GET /api/status`.

### Packet counter reset

The SC drops an uplink whose packet counter is not above the last one, to stop replays. A
class Z end-point that restarts its counter after a power cycle breaks this rule, and the
SC then drops every uplink until the counter passes the old value. The SC logs a warning
once per end-point and hour and counts the drops in `uplinksDroppedReplay`.

When you know the device restarted, reset the counter:

```sh
curl -X POST localhost:8107/api/endpoints/02-00-00-00-00-00-00-01/reset-packet-counter
```

The SC sets `lastPacketCnt` to -1, accepts the next uplink whatever its counter, and sends
the attachment again to every base station. The answer is the end-point. The SC logs the
reset as a security event: an attacker could replay an old uplink once after it. The SC
never resets a counter on its own.

### Uplinks

```json
{
  "id": 3,
  "epEui": "02-00-00-00-00-00-00-01",
  "packetCnt": 3,
  "rxTime": 1795527136116065700,
  "format": 0,
  "userData": "03ABCD",
  "receptions": [
    { "bsEui": "02-00-00-00-00-00-0B-01", "rxTime": 1795527136116065700, "snr": 12, "rssi": -75 }
  ]
}
```

`rxTime` is the time of reception in nanoseconds since 1970 (UTC). `userData` is the
payload as hex. `receptions` has one entry per base station that received it.

### Usage counters

```json
[
  {
    "acEui": "02-8F-D3-66-21-EF-F2-B6",
    "day": "2026-11-24",
    "counters": { "registrations": 1, "uplinks": 3, "uplinks_delivered": 3 },
    "activeEndPoints": 1
  }
]
```

| Counter | Meaning |
|---|---|
| `registrations` | End-point registrations received |
| `uplinks` | Uplinks of the end-points of this Application Center |
| `uplinks_delivered` | Uplinks delivered to it |
| `uplinks_buffered` | Uplinks that arrived while it was offline |
| `uplinks_dropped` | Buffered uplinks that were older or more than the limit |
| `downlinks_queued` | Downlinks queued at a base station |
| `downlinks_sent` | Downlinks the base station reported as sent |
| `activeEndPoints` | End-points that sent at least once that day |

## simple-ac

| Method and path | What it does |
|---|---|
| `GET /api/status` | Version, EUI, Service Centers and their connection |
| `GET /api/servicecenters` | The Service Centers from `data/sc` |
| `POST /api/servicecenters/{name}/request` | Create key and certificate request for a Service Center |
| `POST /api/servicecenters` | Import a bundle and connect |
| `GET /api/servicecenters/{name}/status` | Ask a Service Center for its status and its base stations |
| `DELETE /api/servicecenters/{name}` | Disconnect and move its folder to `data/sc-removed`, see [several Service Centers](application-center.md#several-service-centers) |
| `GET /api/endpoints` | All end-points with registrations and state, without keys |
| `POST /api/endpoints` | Add or replace an end-point and register it at every connected Service Center |
| `GET /api/endpoints/{eui}` | One end-point |
| `DELETE /api/endpoints/{eui}` | Deregister an end-point everywhere and remove it |
| `GET /api/uplinks?ep={eui}&limit={n}` | The newest uplinks, default 50, see [uplinks](#uplinks-of-simple-ac) |
| `POST /api/endpoints/{eui}/redecode` | Decode the stored uplinks of an end-point again, see [blueprints](blueprints.md#decode-stored-uplinks-again) |
| `GET /api/downlinks?ep={eui}&state={state}&limit={n}` | The newest downlinks, default 50 |
| `GET /api/endpoints/{eui}/downlinks` | The downlinks of one end-point |
| `POST /api/endpoints/{eui}/downlinks` | Queue a downlink, see [downlinks](downlinks.md) |
| `DELETE /api/endpoints/{eui}/downlinks/{queId}` | Revoke a downlink that was not sent yet |
| `GET /api/endpoints/{eui}/dlreports` | DL RX acknowledgements, status and statistics of the end-point |
| `GET /api/manufacturers` | Keys and certificates that End-Point Passport signatures are checked against |
| `POST /api/manufacturers` | Add one, see [manufacturer keys](#manufacturer-keys) |
| `DELETE /api/manufacturers/{name}` | Remove one |
| `POST /api/passports?name={file}` | Import an End-Point Passport file, see [passports](passports.md) |
| `GET /api/passports` | The last 100 imports |
| `GET /api/passports/{id}` | The report of one import |
| `GET /api/passportkeys` | The keys simple-ac decrypts `encKeys` with, without the secret part |
| `POST /api/passportkeys` | Create an RSA key pair, or add a key, see [passport keys](#passport-keys) |
| `GET /api/passportkeys/{kid}/public` | The public key of an RSA key pair, as PEM, for the manufacturer |
| `DELETE /api/passportkeys/{kid}` | Remove a key |
| `GET /api/blueprints` | The stored [blueprints](blueprints.md) |
| `POST /api/blueprints` | Check and store a blueprint, the body is the blueprint |
| `GET /api/blueprints/{typeEui}` | One blueprint, as it was added |
| `DELETE /api/blueprints/{typeEui}` | Remove a blueprint |
| `POST /api/blueprints/{typeEui}/decode` | Decode a payload, body `{"format":0,"payload":"0A 1B"}` |
| `POST /api/blueprints/{typeEui}/redecode` | Decode the stored uplinks of all end-points with this blueprint again |
| `PUT /api/endpoints/{eui}/blueprint` | Set the blueprint of an end-point, body `{"blueprint":"<typeEui>"}` |
| `PUT /api/endpoints/{eui}/decoder` | Set the [OMS decoder](oms.md) of an end-point, body `{"decoder":"oms","omsKey":"<key>"}` |
| `POST /api/oms/decode` | Decode a wireless M-Bus / OMS telegram, body `{"payload":"<hex>","omsKey":"<key>"}`, `"format":131` for OMS over mioty |

The body of `POST /api/endpoints` has the same fields as on simple-sc, plus an optional
`name` and `blueprint`, the `typeEui` of a stored blueprint, and `decoder`, `omsKey`
and `omsAddress` for the [OMS decoder](oms.md). The OMS key is never returned, the
end-point shows `"omsKeySet": true`. An end-point shows where it is registered:

```json
{
  "epEui": "02-00-00-00-00-00-00-01",
  "class": "a",
  "state": { "status": "attached", "lastServiceCenter": "lab", "lastBaseStation": "02-00-00-00-00-00-0B-01" },
  "registrations": [ { "serviceCenter": "lab", "state": "registered" } ]
}
```

`state` of a registration is `registered`, `pending` (the Service Center is not connected,
it is registered after the next connect) or `failed` with an `error`.

`state` of the end-point also has `lastPacketCnt`, and `attachCnt` once the Service
Center reported an over-the-air attach or detach. After an attach `lastPacketCnt` is -1
until the first uplink, because the end-point starts counting again.

### Uplinks of simple-ac

```json
{
  "id": 12,
  "serviceCenter": "lab",
  "epEui": "02-00-00-00-00-00-00-01",
  "packetCnt": 42,
  "format": 0,
  "userData": "0A1B",
  "dlOpen": true,
  "responseExp": false,
  "dlAck": true,
  "values": { "temperature": 21.5 }
}
```

`dlOpen`, `responseExp`, `dlAck` and `duplicate` are the flags the Service Center sent
(`duplicate` only if it sent one). `values` are the decoded values, or `decodeError` says
why decoding failed. An uplink with an empty payload is not decoded, it has `note`
`"empty payload"`, or `"detach"` when it is the detach message of the end-point.

### Manufacturer keys

Every end-point record of an End-Point Passport file is signed by its manufacturer.
simple-ac accepts a record only if the signature matches a key you added here. Add either
the manufacturer's verification key, a `PUBLIC KEY` (ECDSA P-256), or a certificate
authority you agreed on with the manufacturer, a `CERTIFICATE`. With a certificate, the
record has to carry the signing certificate in its `x5c` header, and that certificate
has to chain up to yours. A certificate that only comes with the record is never trusted.

```sh
curl --data-binary @acme.pem "localhost:8108/api/manufacturers?name=acme"
```

The body can also be JSON, `{"name": "acme", "pem": "..."}`. Compare the `fingerprint`
in the answer with the one the manufacturer gives you, it is the SHA-256 of the key or
certificate. An entry is not replaced, remove it first.

### Passport keys

The keys of the end-points come encrypted in the passport, for one key of
simple-ac. Create an RSA key pair and give the public key to the manufacturer:

```sh
curl -X POST localhost:8108/api/passportkeys -d '{"kid":"ac-1"}'
curl -o ac-1.pem localhost:8108/api/passportkeys/ac-1/public
```

Or add a key you agreed on with the manufacturer: an AES-256 key for `A256KW`, as 64 hex
digits, or an RSA private key you already have, as `PRIVATE KEY` PEM, with at least 3072
bits:

```sh
curl -X POST localhost:8108/api/passportkeys -d '{"kid":"psk-1","alg":"A256KW","key":"<64 hex digits>"}'
```

The `kid` has to be the one the manufacturer puts into the passport. simple-ac never gives
the secret part of a key out again. A key is not replaced, remove it first.
