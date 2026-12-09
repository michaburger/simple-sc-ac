# Blueprints and payload decoding

A blueprint describes the payload formats of an end-point type: which bits carry which
value, in which unit. Blueprints are defined by the mioty Application Layer Specification
of the [mioty Alliance](https://mioty-alliance.com). With a blueprint, simple-ac decodes
every uplink of an end-point into named values.

## The blueprint engine

simple-ac decodes with a blueprint engine written in JavaScript, which runs inside
simple-ac. The engine is a separate file and not part of simple-sc-ac yet. Put it at
`data/blueprint/engine.js`, or name it in the [configuration](configuration.md#blueprint-payload-decoding).
simple-ac runs the self-test of the engine at start and refuses an engine that fails it:

```
blueprint engine loaded  file=data/blueprint/engine.js version=1.0.0 took=14ms
```

Without an engine, simple-ac still stores blueprints, but does not check them and does not
decode.

## Add a blueprint

```sh
curl --data-binary @sensor.json localhost:8108/api/blueprints
```

simple-ac checks the blueprint and stores it under its `typeEui`. A blueprint with errors
is refused with the list of `findings`. Warnings are shown but do not stop it. A blueprint
with the same `typeEui` replaces the old one.

The check is the mioty Application Layer Specification v1.1.0 and nothing else. An error
means that the blueprint breaks a rule the specification states, and each finding ends
with its clause, for example `(ALS 2.2.3)`. Some vendor blueprints break such rules and
are refused even though other decoders accept them: a lowercase `typeEui`, a format id
from a reserved range, or two components with the same name. Correct such a blueprint
before you add it, or ask the vendor for a corrected one. A warning means that the specification is
unclear there, or that the blueprint is legal but very likely wrong, for example a
placeholder `typeEui` or a unit that is not an SI symbol.

Try it on a payload before you use it:

```sh
curl -X POST localhost:8108/api/blueprints/70B3D56770000000/decode -d '{"format":0,"payload":"0A 1B"}'
```

```json
{ "ok": true, "values": { "chipTemperature": 2587 } }
```

## Decode the uplinks of an end-point

Give the end-point the `typeEui` of its blueprint, when you add it:

```sh
curl -X POST localhost:8108/api/endpoints \
  -d '{"epEui":"02-00-00-00-00-00-00-01","nwkKey":"000102030405060708090A0B0C0D0E0F","blueprint":"70B3D56770000000"}'
```

or later:

```sh
curl -X PUT localhost:8108/api/endpoints/02-00-00-00-00-00-00-01/blueprint -d '{"blueprint":"70B3D56770000000"}'
```

An end-point from an [End-Point Passport](passports.md) with the protocol descriptor
`mioty.blueprint` brings its blueprint along: simple-ac stores it and uses it, together
with the calibration values of the passport.

Every uplink of the end-point is then decoded with the format number the uplink carries.
`GET /api/uplinks` shows the `values`, or a `decodeError` if the payload does not fit the
blueprint.

An uplink with an empty payload is not decoded. It shows `"note": "empty payload"`, or
`"note": "detach"` when it is the detach message of the end-point.

## Decode stored uplinks again

Stored uplinks keep the values of the blueprint they were decoded with. After you
replace a blueprint, decode them again:

```sh
curl -X POST localhost:8108/api/blueprints/70B3D56770000000/redecode
curl -X POST localhost:8108/api/endpoints/02-00-00-00-00-00-00-01/redecode
```

The first decodes the uplinks of all end-points with this blueprint, the second those of
one end-point, with its blueprint or its [OMS decoder](oms.md). Each uplink gets the new
`values` or a `decodeError`. The answer counts them:

```json
{ "endPoints": 1, "uplinks": 120, "decoded": 118, "failed": 1, "skipped": 1 }
```

`skipped` are uplinks with an empty payload, or of an end-point without blueprint and
decoder.

For wireless M-Bus and OMS meter telegrams, use the [OMS decoder](oms.md) instead of a
blueprint.
