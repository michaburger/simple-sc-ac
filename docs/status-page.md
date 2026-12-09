# Status page

`simple-status` shows what simple-sc and simple-ac are doing on one web page: base
stations, end-points, Application Centers, Service Centers, the latest uplinks and
downlinks. It refreshes every 10 seconds.

The page is read only. It reads the [REST interfaces](rest-api.md) of both programs and
passes on GET requests only, so nothing can be changed through it. It has a login, so you
can put it on the internet, for example as the public device URL on [balena](balena.md).
Use HTTPS in front of it when you do: the login is HTTP basic authentication.

## Run it

Next to a running simple-sc and simple-ac on the same computer:

```sh
./bin/simple-status
```

Open `http://localhost:8080` and log in as `admin`. On the first start simple-status makes
a password, keeps it in `data/status/password` and writes it to the log once:

```
{"level":"WARN","msg":"status page password created, set SSCAC_STATUS_PASSWORD to choose your own","username":"admin","password":"…"}
```

To choose your own password, set `SSCAC_STATUS_PASSWORD`. The REST interfaces it reads are
set with `SSCAC_STATUS_SC_URL` and `SSCAC_STATUS_AC_URL`, all settings are in
[configuration](configuration.md#simple-status).

## What it shows

| Tab | Sections | REST calls |
|---|---|---|
| Service Center | Base stations, Application Centers, usage of the last 7 days, end-points, latest uplinks and downlinks | `GET /api/status`, `/api/basestations`, `/api/applicationcenters`, `/api/usage`, `/api/endpoints`, `/api/uplinks`, `/api/downlinks` of simple-sc |
| Application Center | Service Centers, end-points, latest uplinks with decoded values, downlinks | `GET /api/status`, `/api/servicecenters`, `/api/endpoints`, `/api/uplinks`, `/api/downlinks` of simple-ac |

A program without an address is not shown.

The end-point table of the Service Center shows the last uplink, the uplinks simple-sc
dropped (not attached / replay) and a diagnosis. Hover over it for the advice:

| Diagnosis | What to check |
|---|---|
| No uplink since attPrp | The base stations know the end-point, but nothing arrived since. Check the EUI, the key and the short address in the device |
| Replay drops | The device sends an old packet counter. If it restarted its counter, [reset it](rest-api.md#packet-counter-reset) |
| Uplinks while not attached | The device thinks it is attached. Detach it locally and attach it again |

The base station table shows "eqSnr constant" when the base station sends the same
`eqSnr` in every reception. Use `snr` and `rssi` for its link quality, see
[reception values](base-stations.md#reception-values).

A downlink the Service Center refused shows its error code and message.

## Admin pass-through

With `SSCAC_STATUS_ADMIN_LISTEN` set, for example to `:8081`, simple-status opens a second
port that passes every request on to the REST interfaces, writes included, after the same
login: `/sc/api/...` to simple-sc, `/ac/api/...` to simple-ac. It serves no page. Use it
where the REST interfaces themselves are not reachable, for example on [balena](balena.md).
Never make this port public. `GET /healthz` answers without a login, for
health checks.
