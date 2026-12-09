# Downlinks

simple-ac sends data to class A end-points through simple-sc. A class A end-point listens
only for a short time after one of its own uplinks, the downlink window, and only when
that uplink says so (`dlOpen`). The base station sends the downlink in such a window.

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

The answer is the stored downlink, with its queue ID `queId` and its `state`:

| State | Meaning |
|---|---|
| `held` | In the AC queue, waiting for an uplink with `dlOpen` |
| `queued` | At the base station, waiting for a window |
| `sent` | Sent in a window. `result` has `bsEui`, `txTime`, `packetCnt` and `dlClass` |
| `expired` | No window came in time, or all its packet counters lie behind |
| `invalid` | The base station could not use it |
| `revoked` | You took it back |
| `failed` | The Service Center refused it, `error` says why |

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

When the end-point acknowledges a downlink in its next uplink, the base station reports
it, and simple-ac stores the report (`dlRxAck`, BSSCI 1.1 base stations only, experimental). The same
goes for the reception quality the end-point measured (`dlRxStat`) and its statistics
(`dlRxStcs`):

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

- Class A only. Class B and C downlinks come in a later version.
- Results and reports for an Application Center that is not connected are not kept.
- simple-sc does not send `ulDataTx`; an Application Center that asks gets "UL TX not
  supported".
