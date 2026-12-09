# Connecting a base station

A base station opens a TLS connection to simple-sc and keeps it open. Both sides show a
certificate: simple-sc its server certificate, the base station a client certificate
issued by the certificate authority of simple-sc. You need three things on the base
station:

1. the address and port of simple-sc (port **16107** unless you changed it),
2. the CA certificate of simple-sc, `data/ca/ca.pem`,
3. a client certificate and key for this base station, issued with `simple-sc ca issue`.

## 1. Make sure the server certificate fits the address

simple-sc issues its server certificate once, at the first start, for the host name of
the computer, `localhost` and `127.0.0.1`. A base station that connects to an IP address
or another name checks that name against the certificate. Add the names before the first
start:

```sh
SSCAC_BSSCI_CERT_HOSTS=192.168.1.10,sc.example.org ./bin/simple-sc
```

To change them later, stop simple-sc, delete `data/ca/sc.pem` and `data/ca/sc.key`, and
start it with the new `SSCAC_BSSCI_CERT_HOSTS`. The certificate authority stays the same,
so base stations do not need new certificates.

## 2. Issue a certificate for the base station

Use the EUI-64 of the base station, as printed on it or shown in its web interface:

```sh
./bin/simple-sc ca issue -name bs-1 -eui 70-B3-D5-00-00-00-00-01
```

```
certificate data/ca/issued/bs-1.pem
key         data/ca/issued/bs-1.key
CA          data/ca/ca.pem
fingerprint 1EF2E05FBCD8F30843FE82A12EB6266AA2B95E7943F56AA960404902D4D37537
```

## 3. Configure the base station

In the configuration of the base station, usually its web interface:

| Setting | Value |
|---|---|
| Service Center address | the address you added in step 1 |
| Service Center port | 16107 |
| CA certificate | `data/ca/ca.pem` |
| Client certificate | `data/ca/issued/bs-1.pem` |
| Client key | `data/ca/issued/bs-1.key` |

The names of these settings differ between products. Some base stations call the
Service Center "network server" or "backend".

Make sure the computer running simple-sc accepts incoming connections on port 16107. On
Windows, allow simple-sc in the firewall dialog that appears at the first start, or add a
rule for TCP port 16107.

## 4. Accept the base station

By default a new base station is connected as **pending**: simple-sc keeps the
connection, but gives it no end-points and ignores its uplinks until you accept it. This
way nobody can join your network just by having a certificate.

```sh
curl localhost:8107/api/basestations
```

```json
[ { "bsEui": "70-B3-D5-00-00-00-00-01", "state": "pending", "connected": true, ... } ]
```

```sh
curl -X POST localhost:8107/api/basestations/70-B3-D5-00-00-00-00-01/accept
```

From now on the base station is **enabled**. simple-sc sends it all attached end-points
and handles its attach requests and uplinks. The certificate is bound to this EUI: the
same EUI with another certificate is refused.

To lock a base station out:

```sh
curl -X POST localhost:8107/api/basestations/70-B3-D5-00-00-00-00-01/disable
```

## How simple-sc treats unknown base stations

Set with `SSCAC_BSSCI_UNKNOWN_BASE_STATIONS`:

| Value | Behaviour |
|---|---|
| `pending` (default) | Connected, but no end-point data until accepted |
| `accept` | Accepted at first contact. For a lab with only your own devices |
| `reject` | Refused. Only base stations you entered before may connect |

## BSSCI version

The base station asks for a version when it connects. simple-sc speaks 1.0 and 1.1 and
uses the one the base station asks for. 1.0 is the supported version. 1.1 is experimental:
it works with `sim-bs` but has not been tested with real base stations. On 1.0 there are no
class B and C features. See
`SSCAC_BSSCI_POLICY` in the [configuration](configuration.md).

With the test policy `offer-highest`, simple-sc answers a 1.0 request with 1.1 first. A
base station that does not speak 1.1 refuses it, some with an error, some by closing the
connection, and some connect again at once with the same request. simple-sc remembers the
refusal for 24 hours per base station EUI and answers its next connects with the version
it asks for, as with `follow`. The log shows it once:

```
WARN base station refused offered version 1.1.0, falling back to 1.0.0
```

The memory is lost when simple-sc restarts, the base station then refuses once more.
Base stations that accept 1.1 are not affected.

## Reception values

simple-sc stores and forwards `snr`, `rssi` and `eqSnr` of every reception as the base
station sends them. Some base stations send the same `eqSnr` in every reception, whatever
the end-point. When the last 20 receptions of a base station, from at least three
end-points, all carry the same `eqSnr`, simple-sc flags the base station:
`"eqSnrConstant": true` in `GET /api/basestations` and in the status page, and once per
hour in the log:

```
WARN base station reports the same eqSnr in every reception, it does not reflect the link quality
```

Use `snr` and `rssi` for the link quality of such a base station, and check for a firmware
update. The flag clears with the first reception that carries another value. It is kept
in memory only and starts clear after a restart.

## When the connection is lost

A base station that loses its connection can resume the session when it connects again.
simple-sc keeps the session for 48 hours, see `session_retention` in the
[configuration](configuration.md). On a resume the base station keeps the end-points it
knows, simple-sc does not send them again. A new session, or a resume that does not fit,
starts over: simple-sc sends all attached end-points again and drops the downlinks that
were waiting at the base station. A base station that disconnects without asking to keep
the session starts over next time.

The kept sessions are stored in `sc.sqlite`, so a base station can also resume after
simple-sc restarts, for example after a container update. Stop simple-sc normally
(`SIGTERM`, `docker stop`): it then writes the sessions before it exits. After a crash or
a power loss the base stations start a new session.

## Adding end-points

End-points have to be known to simple-sc before they can attach. With an Application
Center, add them there, it registers them at simple-sc, see
[connecting an Application Center](application-center.md#add-end-points). Without one,
add each on simple-sc with its EUI and network key, see the [REST interface](rest-api.md).
An end-point that sends without attaching first (unidirectional, class Z) is added with
`"preAttach": true` and its short address, and simple-sc passes it to all base stations
at once.

## Several base stations

An end-point is often heard by more than one base station. simple-sc merges the copies of
one uplink into one. For an attach or a detach over the air, simple-sc lets only the first
base station answer the end-point. The others get error 115 (EINPROGRESS) "Attachment
handled by other Base Station" or "Detachment handled by other Base Station", also when
their copy arrives just after the first base station completed the attach or detach (for
twice `response_timeout`). Two answers in the same downlink window would collide, and the
end-point would get none. An attach with an attach counter that is not above the last one
is refused with error 1 (EPERM) as a replay.

simple-sc changes the end-point to detached only when the answering base station completes
the detach. If it does not, the end-point stays attached, as the device does. An end-point
that repeats a detach after simple-sc detached it gets the answer again.

## When it does not connect

| Symptom in the log of simple-sc | Cause |
|---|---|
| Nothing at all | The base station does not reach the address or port, or a firewall blocks it |
| `TLS handshake failed` | Wrong CA on the base station, client certificate not issued by this CA, or the address is not in the server certificate (step 1) |
| `connect refused: unknown base station` | `reject` mode and the base station is not entered |
| `connect refused: certificate does not match` | The EUI is bound to another certificate |
| `connect refused: EUI already connected` | A second connection with the same EUI, often an old one not yet closed. Wait a moment |
| `connect refused: version` | The base station asks for a BSSCI version simple-sc does not know |

`trace-view data/trace/trace.jsonl` shows the exact messages.
