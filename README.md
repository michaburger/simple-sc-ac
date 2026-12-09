# simple-sc-ac

An open source mioty Service Center and Application Center, small enough to read and run
yourself. Connect a mioty base station to your own laptop, a Raspberry Pi or a small cloud
machine, and see what your end-points send.

```
End-point ~~radio~~> Base station ──BSSCI──> simple-sc ──SCACI──> simple-ac ──MQTT──> Your application
```

- **simple-sc** is the Service Center. Base stations connect to it, it attaches the
  end-points and collects their uplinks.
- **simple-ac** is the Application Center. It holds your end-points and their keys,
  registers them at one or more Service Centers and receives their uplinks.

## What works today

- simple-sc accepts base stations over BSSCI 1.0, with TLS and client certificates.
  BSSCI 1.1 is experimental: it works with the simulated base station but has not been
  tested with real base stations.
- End-points attach over the air or are pre-attached. Uplinks received by several base
  stations are merged into one.
- simple-ac connects to Service Centers over SCACI 1.1, registers its end-points there and
  receives their uplinks and status. Uplinks are kept while it is offline. With several
  Service Centers, an uplink that two networks hear arrives once.
- Onboarding with certificates: the Service Center decides which Application Centers may
  connect, and an end-point belongs to the Application Center that registered it.
- simple-ac imports End-Point Passport files: signed records, keys encrypted for the
  Application Center, a report for every refused end-point.
- simple-ac decodes payloads with blueprints, given the blueprint engine, and wireless
  M-Bus / OMS meter telegrams, also encrypted ones.
- Class A downlinks from simple-ac through simple-sc to the end-point, with results,
  revoke, acknowledgements and reception reports.
- An optional MQTT output in the form of the earlier Fraunhofer Application Center, for
  existing integrations.
- After a lost connection or a restart of simple-sc, base stations and Application
  Centers resume their session.
- Local REST interfaces on both programs.
- `simple-status`, a read-only status page with login for both programs.
- A balena release: Service Center, Application Center, status page and MQTT broker on a
  Raspberry Pi, the status page on the public device URL.
- `sim-bs`, a simulated base station, so you can try everything without hardware.
- `trace-view`, to read every message that went over the wire.
- `passport-gen`, to make test passport files.

The ACINT MQTT interface is not there yet. Class B and C come in a later version.

## What it is not

- Not a production network server: no high availability, no user management, no billing.
- Not a replacement for commercial mioty backends. It is simple on purpose.

## Quick start

You need [Go](https://go.dev/dl/) 1.26 or newer.

```sh
git clone https://github.com/michaburger/simple-sc-ac.git
cd simple-sc-ac
go build -o bin/ ./cmd/...
./bin/simple-sc
```

simple-sc creates a `data` folder with its identity and a lab certificate authority, and
waits for base stations on port 16107. On Windows, run the commands in Git Bash. The
[getting started guide](docs/getting-started.md) takes you from here to a first uplink in
simple-ac in a few minutes, with a simulated base station.

## Connect a base station

A base station connects to simple-sc over TLS, with a client certificate from the lab
certificate authority of simple-sc.

1. Start simple-sc with the address the base station uses for it, so that it is in the
   server certificate: `SSCAC_BSSCI_CERT_HOSTS=192.168.1.10 ./bin/simple-sc`.
2. Issue a certificate for the base station, with its EUI-64:
   `./bin/simple-sc ca issue -name bs-1 -eui 70-B3-D5-00-00-00-00-01`.
3. On the base station, set address, port 16107, the CA certificate `data/ca/ca.pem`,
   and the client certificate and key from `data/ca/issued/`.
4. Accept it once it shows up as pending:
   `curl -X POST localhost:8107/api/basestations/70-B3-D5-00-00-00-00-01/accept`.

The details and what to do when it does not connect are in
[connecting a base station](docs/base-stations.md). The base stations tested so far are
in [tested devices](docs/tested-devices.md).

## Documentation

| Guide | What you learn |
|---|---|
| [Installation](docs/installation.md) | Build from source, run with Docker, the data folder |
| [Getting started](docs/getting-started.md) | simple-sc and simple-ac on one computer, an end-point, a simulated base station, the uplinks |
| [Connecting a base station](docs/base-stations.md) | Certificates, address and port, accepting a new base station |
| [Connecting an Application Center](docs/application-center.md) | Onboarding simple-ac, adding end-points, receiving uplinks |
| [End-Point Passports](docs/passports.md) | Importing the end-points a manufacturer delivers |
| [Blueprints](docs/blueprints.md) | Decoding payloads into named values |
| [Wireless M-Bus and OMS](docs/oms.md) | Decoding meter telegrams, with the key of the meter |
| [Downlinks](docs/downlinks.md) | Sending data to an end-point, results and reports |
| [Legacy MQTT output](docs/legacy-mqtt.md) | Using simple-ac with integrations written for the evaluation kit |
| [Configuration](docs/configuration.md) | Every setting, as file entry and as environment variable |
| [REST interface](docs/rest-api.md) | Endpoints of the local admin interfaces |
| [Docker Compose](docs/compose.md) | Service Center, Application Center and MQTT broker on one machine, also with two of either |
| [Running on fly.io](docs/fly-io.md) | Deploy simple-sc to the cloud, and keep the cost low |
| [Running on balena](docs/balena.md) | Everything on a Raspberry Pi next to the base station, status page on the public device URL |
| [Status page](docs/status-page.md) | The read-only web page of `simple-status`, login and settings |
| [Tools](docs/tools.md) | `sim-bs`, `passport-gen` and `trace-view` |
| [Testing](docs/testing.md) | The tests for every change, the smoke test, the checklist before a pull request |
| [Tested devices](docs/tested-devices.md) | Base stations and end-points run with simple-sc-ac, and what was tested |

## mioty interfaces

| Interface | Between | Versions |
|---|---|---|
| BSSCI | Base station and Service Center | 1.0, and 1.1 as experimental, chosen per base station |
| SCACI | Service Center and Application Center | 1.1 |
| ACINT | Application Center and application, over MQTT | 0.0.1 (in progress) |

The specifications are published by the [mioty Alliance](https://mioty-alliance.com).
simple-sc-ac keeps the message definitions of each interface version in
[schema files](schemas/README.md), built into the programs. Some versions are drafts and
will still change, so expect breaking changes. Nothing here is a normative statement
about mioty.

## Licence

Apache License 2.0, see [LICENSE](LICENSE). The OMS decoder follows
[m-bus-parser](https://github.com/maebli/m-bus-parser) (MIT License), its notice is in
[internal/ac/oms/oms.go](internal/ac/oms/oms.go).

## Questions and bugs

Open an issue on GitHub.
