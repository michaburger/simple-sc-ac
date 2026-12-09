# Wireless M-Bus and OMS payloads

Some end-points carry meter readings as wireless M-Bus telegrams (EN 13757-4) with the
OMS application layer, for example a radio converter that reads a water or heat meter
and sends its telegrams over mioty. simple-ac decodes them into named values, also when
they are encrypted.

## What it decodes

- The link layer, with or without the L-field, also format A frames with their CRCs.
  A payload may also start right at the transport layer.
- OMS over mioty (OMS-TR08): an uplink with format `0x83` (131) starts with one byte,
  the MBAL-CL, then the transport layer. simple-ac removes that byte before decoding and
  shows it as `meter.mbal` (hex).
- The extended link layer (CI `8C` to `8F`), without its own encryption.
- The transport layer with short (`7A`) or long (`72`) header, or none (`78`).
- OMS security modes 0 (none), 5 (AES-128-CBC) and 7 (AES-128-CBC with a derived key
  and a checked MAC, in the authentication and fragmentation layer `90`).
- The data records with the standard value types of EN 13757-3, the extensions `FB` and
  `FD`, storage number, tariff, subunit and function.

Not supported: security modes 10 and 13, fragmented telegrams, wired M-Bus frames, and
manufacturer specific records (their bytes are shown as hex).

## Set the decoder of an end-point

Give the end-point the decoder `oms` and the AES key of the meter, the one the meter
manufacturer gives you (32 hex digits):

```sh
curl -X POST localhost:8108/api/endpoints -d '{
  "epEui": "70-B3-D5-00-00-00-00-01", "nwkKey": "000102030405060708090A0B0C0D0E0F",
  "class": "z", "preAttach": true, "shAddr": "0001",
  "decoder": "oms", "omsKey": "<key of the meter>"
}'
```

or later, for an end-point you added before:

```sh
curl -X PUT localhost:8108/api/endpoints/70-B3-D5-00-00-00-00-01/decoder \
  -d '{"decoder": "oms", "omsKey": "<key of the meter>"}'
```

| Field | Meaning |
|---|---|
| `decoder` | `oms`. `""` removes the decoder, the end-point is then decoded with its blueprint, if it has one |
| `omsKey` | AES-128 key of the meter, 32 hex digits. Not needed for telegrams without encryption |
| `omsAddress` | Address of the meter, `ID-MAN-VV-TT`, e.g. `03146738-25B3-01-37` or `03146738-IMS-01-37`. Only needed when the payload has no link layer and a short transport header |

simple-ac never shows the key and never writes it to the log. The end-point shows
`"omsKeySet": true` instead. Replacing the end-point without `decoder`, by a passport
import or over legacy MQTT, keeps the decoder. Removing the end-point removes it.

An end-point with the `oms` decoder is not decoded with its blueprint.

## See the values

```sh
curl "localhost:8108/api/uplinks?ep=70-B3-D5-00-00-00-00-01&limit=1"
```

```json
{
  "userData": "2E4493157856341233037A2A00200559...",
  "values": {
    "meter": { "address": "12345678-1593-33-03", "manufacturer": "ELS", "id": "12345678",
               "version": 51, "deviceType": 3, "ci": "7A", "accessNumber": 42, "status": 0, "securityMode": 5 },
    "volume": 28504.27,
    "dateTime": "2008-05-31T23:50:00",
    "errorFlags": 0
  }
}
```

`meter` holds the address of the meter and the header of the telegram. Each data record
is a value under its quantity, with a suffix when it is not the current value: the
function (`_max`, `_min`, `_error`), then `_storage<n>`, `_tariff<n>` and `_subunit<n>`,
e.g. `volume_storage1` for the volume on the last due date. Numbers are scaled to the
unit: m3, Wh, W, °C, bar and so on. Dates are text. The [legacy MQTT
output](legacy-mqtt.md) shows them in `components`, with their unit.

When a telegram does not decode, the uplink shows `decodeError`, e.g.
`oms: decryption failed, wrong key?`.

## Try a payload or a key

```sh
curl -X POST localhost:8108/api/oms/decode \
  -d '{"payload": "2E4493157856341233037A2A0020...", "omsKey": "<key>"}'
```

With `"epEui"` instead of `omsKey`, the key and address of that end-point are used. Add
`"format": 131` for a payload of an OMS over mioty uplink, which starts with the MBAL-CL
byte. The answer lists every record with its unit, or the reason the telegram does not
decode.

After you change the key or the decoder of an end-point, decode its stored uplinks
again with `POST /api/endpoints/{eui}/redecode`, see
[blueprints](blueprints.md#decode-stored-uplinks-again).

The decoder follows [m-bus-parser](https://github.com/maebli/m-bus-parser) by Michael
Aebli (MIT License), see [internal/ac/oms](../internal/ac/oms/oms.go).
