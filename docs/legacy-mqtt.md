# Legacy MQTT output

simple-ac can publish uplinks over MQTT in the form of the earlier Fraunhofer Application
Center, which the mioty evaluation kits use. Node-RED flows, scripts and bridges written
for that interface then work with simple-ac unchanged. The output is off by default.

```toml
[legacy_mqtt]
enabled = true
broker = "mqtt://localhost:1883"
```

or `SSCAC_LEGACY_MQTT_ENABLED=true`. See [configuration](configuration.md#legacy_mqtt-legacy-mqtt-output)
for user name, password and the other settings.

## Topics

`<ac>` is `00-00-00-00-00-00-00-00`, as on the evaluation kit, unless you set `topic_eui`.
EUIs in topics are lower case.

| Topic | Direction | Content |
|---|---|---|
| `mioty/<ac>/<ep>/uplink` | simple-ac publishes, retained | One uplink |
| `mioty/<ac>/<ep>/uplinkDuplicate` | simple-ac publishes | An uplink simple-ac received again, e.g. through a second Service Center |
| `mioty/<ac>/<ep>/status` | simple-ac publishes, retained | `{"attached": true, "registered": true}` |
| `mioty/<ac>/register` | simple-ac subscribes | Add an end-point |
| `mioty/<ac>/deregister` | simple-ac subscribes | Remove an end-point, `{"eui": ...}` |
| `mioty/<ac>/<ep>/downlink` | simple-ac subscribes | Queue a downlink |

An uplink:

```json
{
  "baseStations": [ { "bsEui": 144115188075858689, "rxTime": 1796313864982849000, "rssi": -75, "snr": 12, "profile": "eu1", "mode": "ulp" } ],
  "cnt": 1,
  "data": [10, 27],
  "format": 0,
  "typeEui": 8121069193316532224,
  "components": { "chipTemperature": { "value": 2587, "unit": "", "label": "" } },
  "meta": { "vendor": "...", "name": "..." },
  "dlOpen": false, "responseExp": false, "dlAck": false
}
```

`typeEui` and `meta` come with a [blueprint](blueprints.md), `components` only when the
payload was decoded.

Things to know:

- `bsEui`, `typeEui` and `rxTime` are integers above 2^53. JavaScript, and so Node-RED,
  rounds them. Read them as unsigned 64 bit integers, or as text.
- `rxTime` is the time of reception in nanoseconds, also in a retained uplink that a new
  subscriber gets later. A retained uplink arrives with the retain flag set.
- simple-ac publishes every status again after it connects to the broker. Removing an
  end-point clears its retained status.
- Run the broker with persistence on, otherwise every restart of the broker loses the
  retained messages.
- Two differences from the evaluation kit: `baseStations` has no `subpackets` (a BSSCI 1.0
  base station gives no receive time per subpacket, which SCACI needs), and `meta` holds the
  blueprint's fields instead of firmware and hardware version.

## Register an end-point

```json
{ "eui": 144115188075855873, "nwkKey": "000102030405060708090A0B0C0D0E0F", "bidi": true, "shAddr": 4660, "preAttach": false, "typeEui": 8121069193316532224 }
```

`eui` and `typeEui` can also be text, `"02-00-00-00-00-00-00-01"`. `bidi` false or
missing makes a class z end-point, true a class a end-point. simple-ac registers it at
every connected Service Center, as with `POST /api/endpoints`. There is no answer on MQTT,
the result is in the log and in the status topic.

Anyone who can publish to your broker can add and remove end-points this way. Protect the
broker with a password, or set `accept_register = false`.

## Queue a downlink

Publish to `mioty/<ac>/<ep>/downlink`:

```json
{ "data": [192, 255, 238], "format": 0, "prio": 0, "presched": false, "cnt": 42 }
```

`data` is an array of byte values, or hex text. The rest is optional. `presched` true
queues the downlink at the Service Center at once, otherwise simple-ac holds it until the
next uplink that opens a downlink window. `cnt` sends it only after the uplink with this
packet counter. simple-ac chooses the queue ID itself, a `queId` in the payload is
ignored. Results are in the log and on `GET /api/endpoints/{eui}/downlinks`, see
[downlinks](downlinks.md). Set `accept_downlink = false` to turn the topic off.
