# Running on balena

Run the Service Center, the Application Center, the [status page](status-page.md) and an
MQTT broker on a Raspberry Pi next to your base station, managed with
[balenaCloud](https://www.balena.io/cloud). The status page is also reachable on the
public device URL, from anywhere, behind its login.

```
Base station ──BSSCI :16107──> sc ──SCACI──> ac ──MQTT──> mosquitto :1883
                                │             │
                                └── REST ─────┴──> status :80 ──> public device URL
```

The root `docker-compose.yml` and `balena.yml` of this repository are the balena release.
It works on 64-bit devices: Raspberry Pi 5 and CM5 (device type `raspberrypi5`), CM4 IO
board, Raspberry Pi 4, and x86.

## 1. Create a fleet and add a device

Install the [balena CLI](https://docs.balena.io/reference/balena-cli/) and log in. Create
a fleet with the device type of your board and add a device to it, as the balenaCloud
dashboard explains.

## 2. Tell the Service Center its address

Base stations check the name they connect to against the server certificate of simple-sc.
The certificate is made at the first start, so set the names before the first push. Use
the address of the device in your network and its `.local` name:

```sh
balena env set SSCAC_BSSCI_CERT_HOSTS "sc,<short-uuid>.local,192.168.1.10" --device <uuid>
```

## 3. Push the release

From the root of this repository:

```sh
balena push <your-org>/<your-fleet>
```

balena builds take no build arguments, so the programs show the `version` of
`balena.yml`. Raise it before you push a new release, then the status page tells the
releases apart.

| Service | Port on the device | What |
|---|---|---|
| `sc` | `16107` | Base stations (BSSCI) |
| `sc` | `17107` | Application Centers on other machines (SCACI) |
| `status` | `80` | Status page, read only, also the public device URL |
| `status` | `8081` | Admin pass-through to both REST interfaces, writes allowed, same login |
| `mosquitto` | `1883` | MQTT broker with the [legacy MQTT output](legacy-mqtt.md) of simple-ac |

Each service keeps its state in its own volume. A new release keeps them.

## 4. Open the status page

The first start makes a password and writes it to the log of the `status` service:

```sh
balena logs <uuid> --service status
```

Look for `status page password created`. To choose your own, set the variable
`SSCAC_STATUS_PASSWORD` for the device or the fleet. Open `http://<device address>` in your
network, or switch on the public device URL in the dashboard and open
`https://<uuid>.balena-devices.com`. The user name is `admin`.

## 5. Use the REST interfaces

The REST interfaces of simple-sc and simple-ac have no login, so they are not published on
the device. Use them through port `8081` of the status service instead: it passes every
request on, writes included, after the same login as the status page. `/sc/api/...` goes
to simple-sc and `/ac/api/...` to simple-ac. Port 8081 is not the public device URL. Reach
it in your own network, or from anywhere through a tunnel:

```sh
balena device tunnel <uuid> -p 8081:18081
curl -u admin:<password> localhost:18081/sc/api/status
```

The commands of the other guides work the same way: write `localhost:18081/sc` for
`localhost:8107` and `localhost:18081/ac` for `localhost:8108`. Connect simple-ac to
simple-sc once, as in [Docker Compose](compose.md#connect-simple-ac-to-simple-sc): the
address of simple-sc is `sc:17107`. The bundle carries the key of simple-ac, so use the
tunnel for this step, not plain HTTP in a network you do not trust.

## 6. Connect a base station

Follow [connecting a base station](base-stations.md) with the address of the device and
port `16107`. The image of simple-sc has no shell, so issue the base station certificate
from the host OS of the device. Open it with `balena device ssh <uuid>`, then:

```sh
SC=$(balena-engine ps --format '{{.Names}}' | grep '^sc_' | head -1)
balena-engine exec $SC /app ca issue -name bs-1 -eui 70-B3-D5-00-00-00-00-01
cat /var/lib/docker/volumes/*_sc-data/_data/ca/ca.pem
cat /var/lib/docker/volumes/*_sc-data/_data/ca/issued/bs-1.pem
cat /var/lib/docker/volumes/*_sc-data/_data/ca/issued/bs-1.key
```

Copy the three files to the configuration of the base station. Then accept it through the
admin pass-through:

```sh
curl -u admin:<password> -X POST localhost:18081/sc/api/basestations/70-B3-D5-00-00-00-00-01/accept
```
