# Downlinks

simple-ac sends data to class A end-points through simple-sc. A class A end-point listens
only for a short time after one of its own uplinks, the downlink window, and only when
that uplink says so (`dlOpen`). The base station sends the downlink in such a window.

Class B and C end-points get their downlinks as class A data too, in this version. Class
Z end-points have no downlink.

## Two ways to send

| Way | What happens |
|---|---|
| AC queue (default) | simple-ac holds the downlink. When the end-point sends an uplink with `dlOpen`, simple-ac queues it at the Service Center of that uplink. The base station sends it in a following window |
| Prescheduled (`presched`) | simple-ac queues the downlink at the Service Center at once. The base station sends it in the next window |

simple-sc picks the base station with the best reception of the last uplink of the
end-point, unless you name one with `bsEui`. Without any uplink there is no base station
to send through, and the downlink fails. A base station only qualifies when it holds the
attachment of the end-point, see [at the Service Center](#at-the-service-center).

## Queue a downlink

```sh
curl -X POST localhost:8108/api/endpoints/02-00-00-00-00-00-00-01/downlinks \
  -d '{"data":"C0FFEE","presched":true}'
```

The answer is the stored downlink, with its queue ID `queId`, its `state` and `dlClass`,
the class it is sent as (`a`):

| State | Meaning |
|---|---|
| `held` | In the AC queue, waiting for an uplink with `dlOpen` |
| `queued` | At the base station, waiting for a window |
| `sent` | Sent in a window. `result` has `bsEui`, `txTime`, `packetCnt` and `dlClass` |
| `acknowledged` | Sent, and the end-point confirmed it. `ack` says how and when |
| `unacknowledged` | Sent, but the end-point did not confirm it: its next uplink had `dlAck` false |
| `expired` | No window came in time, or all its packet counters lie behind |
| `invalid` | The base station could not use it |
| `revoked` | You took it back |
| `failed` | The Service Center refused it, `error` says why |

Answers:

| Code | When |
|---|---|
| `201` | Taken. For a class B or C end-point the downlink has a `warning`: it goes out as class A data after the next uplink with `dlOpen` |
| `400` | The request is not valid JSON, or a payload is larger than the limit (`dl_max_bytes`, 200 bytes by default, see [configuration](configuration.md#simple-ac)) |
| `404` | Unknown end-point |
| `409` | `presched` and no connected Service Center has the end-point |
| `422` | The request does not work as it is, e.g. no payload, or a class Z end-point |
| `502` | Stored, but the Service Center refused it: state `failed` |

```json
{
  "queId": 7,
  "epEui": "02-00-00-00-00-00-00-01",
  "state": "acknowledged",
  "dlClass": "a",
  "result": { "result": "sent", "dlClass": "a", "packetCnt": 41, "bsEui": "02-00-00-00-00-00-0B-01" },
  "ack": { "by": "dlAck", "packetCnt": 42, "receivedNs": 1765281600000000000 }
}
```

Fields of the request:

| Field | Meaning |
|---|---|
| `data` | One payload as hex |
| `userData` | Payloads as a list of hex strings, instead of `data` |
| `packetCnt` | With several payloads: the uplink counter after which each one may go out. Use it when the payload depends on the counter, e.g. when you encrypt it yourself |
| `format` | Format byte, 0 to 255 |
| `prio` | Priority, higher goes first |
| `bsEui` | Send through this base station only |
| `presched` | Queue at the Service Center at once |
| `serviceCenter` | Send through this Service Center, default the one of the last uplink |
| `responseExp`, `responsePrio`, `dlWindReq`, `expOnly` | Flags passed to the base station as they are |

## Take a downlink back

```sh
curl -X DELETE localhost:8108/api/endpoints/02-00-00-00-00-00-00-01/downlinks/7
```

A downlink in state `held` or `queued` can be revoked. Once it is sent, it is too late.

## Acknowledgements and reception reports

A class A downlink sent in the window after uplink N is confirmed by the next uplink,
N+1: its flag `dlAck` true makes the downlink `acknowledged`, false makes it
`unacknowledged`. Only downlinks of the current session count: after the end-point
attaches again, its packet counter starts again and older downlinks stay `sent`.

A BSSCI 1.1 base station can also report the acknowledgement as `dlRxAck`. It has the
same effect. Whichever arrives first sets the state, `ack.by` says which one (`dlAck` or
`dlRxAck`). An uplink with `dlAck` true and no downlink in the window before, e.g. the
first uplink after an attach, changes nothing. Every uplink shows its flags `dlOpen`,
`responseExp`, `dlAck` and, if the Service Center sent it, `duplicate`.

simple-ac stores every report: `dlRxAck`, the reception quality the end-point measured
(`dlRxStat`) and its statistics (`dlRxStcs`):

```sh
curl localhost:8108/api/endpoints/02-00-00-00-00-00-00-01/dlreports
```

To ask an end-point for its reception quality, use simple-sc:

```sh
curl -X POST localhost:8107/api/endpoints/02-00-00-00-00-00-00-01/dlrxstatus
```

The base station asks the end-point in the next window and the answer arrives as
`dlRxStat` at simple-ac.

## Try it without hardware

```sh
./bin/sim-bs -ep 02-00-00-00-00-00-00-01:000102030405060708090A0B0C0D0E0F -uplinks 20 -interval 5s -dl-open
```

Queue a downlink while it runs. `sim-bs` prints each downlink it sends.

## At the Service Center

simple-sc sends a downlink only to a base station that holds the attachment of the
end-point: the end-point attached through it, or the base station confirmed the attachment
simple-sc sent it. Otherwise simple-sc refuses the request with error 95 (EOPNOTSUPP)
"No Base Station available for DL" and does not forward it. This also applies when you
name a base station with `bsEui`, and to an end-point that is registered but not attached.

simple-sc keeps every refused request. `GET /api/downlinks` on simple-sc lists it with
state `failed`, the queue ID of the AC (`acQueId`), the POSIX code (`errorCode`) and the
message (`error`):

```json
{
  "queId": 4,
  "acEui": "02-00-00-00-00-00-0C-01",
  "acQueId": 7,
  "epEui": "02-00-00-00-00-00-00-01",
  "bsEui": "02-00-00-00-00-00-0B-01",
  "state": "failed",
  "errorCode": 95,
  "error": "No Base Station available for DL"
}
```

`bsEui` is the base station you named, empty when simple-sc found none.

## Limits

- Class A only. Class B and C end-points get class A delivery, after their next uplink
  with `dlOpen`, and the downlink carries a `warning`. Class B and C downlinks come in a
  later version.
- At most `dl_max_bytes` bytes of user data, 200 by default. Base stations refuse larger
  downlinks, so simple-ac refuses them with `400` before they reach the Service Center.
- Results and reports for an Application Center that is not connected are not kept.
- simple-sc does not send `ulDataTx`; an Application Center that asks gets "UL TX not
  supported".
