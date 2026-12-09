# Service Center, Application Center and broker with Docker Compose

`deploy/compose/docker-compose.yml` runs simple-sc, simple-ac and a Mosquitto broker on one
machine, each with its own volume. Two more files set up
[one Service Center with two Application Centers](#topology-b-one-service-center-two-application-centers)
and [two Service Centers with one Application Center](#topology-c-two-service-centers-one-application-center). simple-ac publishes the
[legacy MQTT output](legacy-mqtt.md) to the broker.

```sh
docker compose -f deploy/compose/docker-compose.yml up -d --build
```

The programs show the version `dev`. To build them with the git commit as version:

```sh
VERSION=$(git describe --tags --always) docker compose -f deploy/compose/docker-compose.yml up -d --build
```

| Port | What |
|---|---|
| `16107` | Base stations connect here |
| `1883` | MQTT broker |
| `127.0.0.1:8107` | REST interface of simple-sc, only from this machine |
| `127.0.0.1:8108` | REST interface of simple-ac, only from this machine |

## Connect simple-ac to simple-sc

Once, after the first start. Ask simple-ac for its EUI:

```sh
curl localhost:8108/api/status
```

Register it at simple-sc with that EUI, and give the bundle to simple-ac:

```sh
curl -X POST localhost:8107/api/applicationcenters \
  -d '{"acEui":"<acEui>","name":"local","scName":"lab","address":"sc:17107"}' > bundle.json
curl -X POST localhost:8108/api/servicecenters --data-binary @bundle.json
```

`sc` is the name of simple-sc inside Compose. Its certificate names `sc` as well. The bundle
holds the key of simple-ac, delete `bundle.json` afterwards.

## Topology B: one Service Center, two Application Centers

`deploy/compose/topology-b.yml` is a network operator with two customers: `ac1` (REST on
port 8108) and `ac2` (port 8109) on one `sc`. Connect each as above, with its own EUI
and its own port. Each one gets the uplinks of its own end-points only, and the Service
Center refuses an end-point that the other one registered first. On the broker, `ac1`
publishes under `mioty/00-00-00-00-00-00-00-01/` and `ac2` under
`mioty/00-00-00-00-00-00-00-02/`.

```sh
docker compose -f deploy/compose/topology-b.yml up -d --build
```

## Topology C: two Service Centers, one Application Center

`deploy/compose/topology-c.yml` is one customer on two networks: `sc1` (base stations on
port 16107, REST on 8107) and `sc2` (base stations on 16117, REST on 8117), and one `ac`.
Connect `ac` to both, with two names:

```sh
curl -X POST localhost:8107/api/applicationcenters \
  -d '{"acEui":"<acEui>","name":"local","scName":"net1","address":"sc1:17107"}' > net1.json
curl -X POST localhost:8117/api/applicationcenters \
  -d '{"acEui":"<acEui>","name":"local","scName":"net2","address":"sc2:17107"}' > net2.json
curl -X POST localhost:8108/api/servicecenters --data-binary @net1.json
curl -X POST localhost:8108/api/servicecenters --data-binary @net2.json
```

What simple-ac does with two networks is in
[several Service Centers](application-center.md#several-service-centers).

## Next steps

- Connect a base station: [base stations](base-stations.md). The CA certificate is in
  the volume: `docker compose -f deploy/compose/docker-compose.yml cp sc:/data/ca/ca.pem .`
- Add end-points on simple-ac, by hand or from a [passport](passports.md).
- Watch the uplinks: `mosquitto_sub -h localhost -t 'mioty/#' -v`
- For [payload decoding](blueprints.md), copy the blueprint engine into the volume of
  simple-ac and restart it:
  `docker compose -f deploy/compose/docker-compose.yml cp engine.js ac:/data/blueprint/engine.js`

The broker keeps retained messages over a restart. It accepts every client: set up
passwords in `deploy/compose/mosquitto.conf` before you open port 1883 to a network.
