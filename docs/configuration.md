# Configuration

simple-sc works without a configuration file. Change a setting with an environment
variable, or put it into a TOML file and start with `-config sc.toml` (or set
`SSCAC_CONFIG`). Environment variables win over the file. An unknown key or variable is an
error, so a typo does not go unnoticed. So is a value that is not in the list of a
setting, such as `mode`, `policy`, `unknown_base_stations` or `log_level`. The program
then does not start and names the key, its variable and the valid values:

```
simple-sc: config: [bssci] mode (SSCAC_BSSCI_MODE) is "Strict", want strict or lenient
```

The environment variable of a setting is `SSCAC_` plus the section and the key in upper
case: `listen` in `[bssci]` is `SSCAC_BSSCI_LISTEN`.

## Example file

```toml
data_dir = "/var/lib/simple-sc"
log_level = "info"

[bssci]
listen = ":16107"
unknown_base_stations = "pending"
cert_hosts = "192.168.1.10,sc.example.org"

[admin]
listen = "127.0.0.1:8107"
```

## General

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `data_dir` | `SSCAC_DATA_DIR` | `data`, `/data` in a container | Where everything is kept |
| `schema_dir` | `SSCAC_SCHEMA_DIR` | `<data_dir>/schemas` | [Schema files](../schemas/README.md) that replace or add to the built-in ones |
| `eui` | `SSCAC_EUI` | derived, see [installation](installation.md#the-eui-of-simple-sc) | EUI-64 of this Service Center, e.g. `70-B3-D5-00-00-00-00-AA` |
| `log_level` | `SSCAC_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `trace_file` | `SSCAC_TRACE_FILE` | `<data_dir>/trace/trace.jsonl` | Message trace, `-` switches it off |

## `[bssci]` base stations

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `listen` | `SSCAC_BSSCI_LISTEN` | `:16107` | Address and port for base stations |
| `unknown_base_stations` | `SSCAC_BSSCI_UNKNOWN_BASE_STATIONS` | `pending` | `pending`, `accept` or `reject`, see [base stations](base-stations.md) |
| `cert_hosts` | `SSCAC_BSSCI_CERT_HOSTS` | | Extra names and addresses for the server certificate, comma separated. Used at the first start only |
| `cert_file`, `key_file` | `SSCAC_BSSCI_CERT_FILE`, `SSCAC_BSSCI_KEY_FILE` | the lab certificate | Your own server certificate and key (PEM) |
| `ca_file` | `SSCAC_BSSCI_CA_FILE` | the lab CA | CA that issues the base station certificates (PEM) |
| `policy` | `SSCAC_BSSCI_POLICY` | `follow` | `follow`: use the version the base station asks for. `offer-highest`: offer the highest version first, a test option. A base station that refuses it gets the version it asks for during the next 24 hours, see [base stations](base-stations.md#bssci-version) |
| `mode` | `SSCAC_BSSCI_MODE` | `lenient` | `lenient` accepts small deviations from the specification and logs them, `strict` refuses them |
| `response_timeout` | `SSCAC_BSSCI_RESPONSE_TIMEOUT` | `5s` | How long to wait for an answer |
| `idle_ping` | `SSCAC_BSSCI_IDLE_PING` | `10s` | Ping after this much silence, `0s` off |
| `session_retention` | `SSCAC_BSSCI_SESSION_RETENTION` | `48h` | How long a lost session is kept, so that the base station can resume it, also after a restart of simple-sc. A negative value turns resume off |
| `status_interval` | `SSCAC_BSSCI_STATUS_INTERVAL` | `60s` | How often to ask base stations for their status, `0s` off |
| `dedup_window` | `SSCAC_BSSCI_DEDUP_WINDOW` | `500ms` | Receptions of the same uplink within this time are merged |

Durations are written like `500ms`, `10s`, `5m`.

## `[scaci]` Application Centers

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `listen` | `SSCAC_SCACI_LISTEN` | `:17107` | Address and port for Application Centers |
| `policy` | `SSCAC_SCACI_POLICY` | `follow` | As for base stations |
| `mode` | `SSCAC_SCACI_MODE` | `strict` | `strict` refuses messages that do not match the specification, `lenient` logs them |
| `response_timeout` | `SSCAC_SCACI_RESPONSE_TIMEOUT` | `5s` | How long to wait for an answer |
| `idle_ping` | `SSCAC_SCACI_IDLE_PING` | `10s` | Ping after this much silence |
| `session_retention` | `SSCAC_SCACI_SESSION_RETENTION` | `48h` | How long a lost session is kept, so that the Application Center can resume it, also after a restart of simple-sc. A negative value turns resume off |
| `buffer_age` | `SSCAC_SCACI_BUFFER_AGE` | `24h` | Uplinks for an offline Application Center are kept this long |
| `buffer_max` | `SSCAC_SCACI_BUFFER_MAX` | `10000` | and at most this many per Application Center |

Application Centers use the lab server certificate and the lab certificate authority,
also when base stations use your own (`cert_file`, `ca_file`). Only Application Centers
added with `simple-sc ac add` can connect.

## `[admin]` REST interface

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `listen` | `SSCAC_ADMIN_LISTEN` | `127.0.0.1:8107` | Address of the [REST interface](rest-api.md), `-` switches it off |

The REST interface has no authentication. Keep it on `127.0.0.1` or on a private
network.

## Using your own certificates

If you have your own PKI, set `cert_file` and `key_file` to the server certificate of
simple-sc and `ca_file` to the CA that issues your base station certificates. simple-sc
then still binds each base station EUI to the certificate it first connected with. These
settings apply to base stations only: Application Centers keep the lab certificate
authority, which `simple-sc ac add` uses for their certificates.

## simple-ac

simple-ac uses the same mechanism: `-config ac.toml` or `SSCAC_` variables. The Service
Centers are not in the configuration, they are the bundles in `data/sc`, added with
`simple-ac sc add`.

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `data_dir`, `schema_dir`, `eui`, `log_level`, `trace_file` | as above | as above | Same as for simple-sc |
| `response_timeout` | `SSCAC_RESPONSE_TIMEOUT` | `5s` | How long to wait for an answer of a Service Center |
| `idle_ping` | `SSCAC_IDLE_PING` | `10s` | Ping after this much silence |
| `dedup_window` | `SSCAC_DEDUP_WINDOW` | `500ms` | With an end-point at several Service Centers: how long to wait for the same uplink from the others |
| `dl_max_bytes` | `SSCAC_DL_MAX_BYTES` | `200` | Largest downlink payload in bytes. Larger ones are refused with `400`, see [downlinks](downlinks.md#limits) |
| `[admin] listen` | `SSCAC_ADMIN_LISTEN` | `127.0.0.1:8108` | Address of the REST interface, `-` switches it off |

### `[passport]` End-Point Passport import

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `allow_plaintext_keys` | `SSCAC_PASSPORT_ALLOW_PLAINTEXT_KEYS` | `false` | Accept `nwkKey` and `appKey` in clear instead of `encKeys` |
| `allow_unsigned` | `SSCAC_PASSPORT_ALLOW_UNSIGNED` | `false` | Accept a passport document without signatures |

Both are for test and development. The specification requires every passport record to be
signed and the keys to be encrypted. simple-ac logs a warning at start when one is on.

### `[blueprint]` payload decoding

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `engine` | `SSCAC_BLUEPRINT_ENGINE` | `<data_dir>/blueprint/engine.js` if it exists | The [blueprint engine](blueprints.md#the-blueprint-engine). A file named here has to load |

### `[legacy_mqtt]` legacy MQTT output

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `enabled` | `SSCAC_LEGACY_MQTT_ENABLED` | `false` | Publish in the form of the earlier Fraunhofer Application Center, see [legacy MQTT](legacy-mqtt.md) |
| `broker` | `SSCAC_LEGACY_MQTT_BROKER` | `mqtt://localhost:1883` | `mqtt://host:port`, or `tls://host:port` for TLS |
| `username`, `password` | `SSCAC_LEGACY_MQTT_USERNAME`, `SSCAC_LEGACY_MQTT_PASSWORD` | | Login at the broker |
| `client_id` | `SSCAC_LEGACY_MQTT_CLIENT_ID` | `simple-ac-<EUI>` | MQTT client ID |
| `topic_eui` | `SSCAC_LEGACY_MQTT_TOPIC_EUI` | `00-00-00-00-00-00-00-00` | AC EUI in the topics |
| `accept_register` | `SSCAC_LEGACY_MQTT_ACCEPT_REGISTER` | `true` | Add and remove end-points over `register` and `deregister` |
| `accept_downlink` | `SSCAC_LEGACY_MQTT_ACCEPT_DOWNLINK` | `true` | Queue downlinks over `mioty/<ac>/<ep>/downlink` |

## Version

The version that `-version`, the log at the start and `GET /api/status` show comes from
the build, not from the configuration. A build without it shows `dev`.

| Build | How to set the version |
|---|---|
| `go build` | `-ldflags "-X github.com/michaburger/simple-sc-ac/internal/common/buildinfo.Version=1.2.3"` |
| Docker image | `--build-arg VERSION=1.2.3` |
| Docker Compose | `VERSION` in the environment of `docker compose`, see [compose](compose.md) |
| balena | `version` in `balena.yml`, see [balena](balena.md#3-push-the-release) |

## simple-status

The [status page](status-page.md) uses the same mechanism: `-config status.toml` or
`SSCAC_` variables.

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `data_dir`, `log_level` | as above | as above | Same as for simple-sc |
| `[status] listen` | `SSCAC_STATUS_LISTEN` | `:8080` | Address of the status page |
| `[status] username` | `SSCAC_STATUS_USERNAME` | `admin` | User name of the login |
| `[status] password` | `SSCAC_STATUS_PASSWORD` | made on first start | Password of the login. When empty, simple-status makes one, keeps it in `<data_dir>/status/password` and writes it to the log once |
| `[status] sc_url` | `SSCAC_STATUS_SC_URL` | `http://127.0.0.1:8107` | REST interface of simple-sc, empty hides the Service Center tab |
| `[status] ac_url` | `SSCAC_STATUS_AC_URL` | `http://127.0.0.1:8108` | REST interface of simple-ac, empty hides the Application Center tab |
| `[status] admin_listen` | `SSCAC_STATUS_ADMIN_LISTEN` | empty, off | Second address that passes every request on to both REST interfaces, writes included, after the same login. Keep it private |
