# Testing

Which tests to run for every change to simple-sc or simple-ac, and how. The same list
applies to people and to coding agents.

## Quick check, before every commit

```sh
gofmt -l .
go mod tidy -diff
go vet ./...
go test ./...
```

`gofmt -l .` and `go mod tidy -diff` must print nothing. The whole run takes about a minute. The scripts do the
same in one step and stop at the first problem:

```sh
./scripts/check.sh
```

```powershell
.\scripts\check.ps1
```

Arguments go to `go test`, e.g. `./scripts/check.sh -count=1` to skip the test cache.

## What CI adds

Every pull request and every push to `main` runs [CI](../.github/workflows/ci.yml):

- the quick check, with `go test -race ./...`. The race detector needs cgo and a C
  compiler. Without one, run the tests without `-race` and let CI do it;
- static builds of `simple-sc`, `simple-ac` and `simple-status` for Linux `amd64` and
  `arm64`, Windows `amd64` and macOS `arm64`;
- the container images for `amd64` and `arm64`, and a first start of each image without
  a configuration file.

## End-to-end tests

The end-to-end tests run simple-sc and simple-ac in the test process, on free ports, with
`sim-bs` as base station. They go through TLS, BSSCI and SCACI like the programs do.

| Test | Package | What it covers |
|---|---|---|
| `TestAttachUplinkDetach` | `internal/sc/bssci` | Connect, attach over the air, propagation to other base stations, deduplicated uplink, detach |
| `TestConnectChecks` | `internal/sc/bssci` | Certificate and EUI checks, the modes for unknown base stations |
| `TestVersionArbitration` | `internal/sc/bssci` | Which BSSCI version a base station gets |
| `TestOfferHighestRefusalFallback` | `internal/sc/bssci` | A 1.0 base station that refuses 1.1 gets 1.0 on its next connect |
| `TestSessionResume` | `internal/sc/bssci` | A base station resumes its session after a connection loss |
| `TestDetachTwoBaseStations`, `TestDetachNotCompleted` | `internal/sc/bssci` | A detach heard by two base stations, a detach that is not completed |
| `TestAttachCopyAfterCompletion` | `internal/sc/bssci` | A copy of an attach that arrives after it was completed |
| `TestDroppedUplinksCounted`, `TestPacketCounterReset` | `internal/sc/bssci` | Uplinks dropped as unknown, detached or replayed, the packet counter reset |
| `TestDownlinkBaseStationWithoutEndPoint` | `internal/sc/bssci` | A downlink for a base station without the attachment is refused |
| `TestEqSnrConstant` | `internal/sc/bssci` | A base station that reports a constant `eqSnr` is flagged |
| `TestCleanCloseSendsNoError` | `internal/sc/bssci` | Closing a session sends no error message |
| `TestACOnboardingToDeregistration` | `internal/e2e` | AC onboarding, registration, attach, uplink and status at the AC, deregistration |
| `TestBufferWhileACOffline` | `internal/e2e` | Uplinks that arrive while the AC is offline follow when it reconnects |
| `TestDeliveryQueueOverflow` | `internal/e2e` | Uplinks faster than the AC takes them: none lost, in order |
| `TestTrustNegative` | `internal/e2e` | Foreign CA, wrong EUI, disabled AC, second session, foreign end-point |
| `TestDownlinkClassA` | `internal/e2e` | Class A downlinks from the AC to `sim-bs`: every state, acknowledgements, revoke, counter dependent data, DL RX status, attach in between. BSSCI 1.1 and 1.0 |
| `TestPassportToDecodedUplink` | `internal/e2e` | Passport import, registration, attach, uplink decoded by the blueprint of the passport. BSSCI 1.1 and 1.0 |
| `TestSCACIResume` | `internal/e2e` | The AC resumes its SCACI session after a connection loss |
| `TestTopologyB` | `internal/e2e` | Two ACs on one SC, each gets only its own uplinks |
| `TestTopologyC` | `internal/e2e` | One AC on two SCs, the same uplink reaches the outputs once |

Run one of them, with the logs of both programs:

```sh
SSCAC_TEST_LOG=1 go test ./internal/e2e -run TestDownlinkClassA -v
```

Two things to know when you write one:

- simple-sc holds every uplink for its deduplication window (200 ms in the tests) before
  it passes it on, while downlink results and reports go to simple-ac at once. Wait for
  the uplink itself at simple-ac before you rely on it.
- In `sim-bs`, the downlink window of an uplink sends only what was queued at the base
  station before that uplink.

A test that fails now and then is a bug, in the test or in the code. Repeat it to find
out, also while the computer is busy, e.g. with a second `go test ./...` running:

```sh
go test ./internal/e2e -run TestDownlinkClassA -count=20
```

## Opt-in tests

These are skipped unless you switch them on.

| Test | How to run | What it does |
|---|---|---|
| `TestLoad` | `SSCAC_LOAD=1 go test ./internal/e2e -run TestLoad -v` | 1000 class z end-points send 50 uplinks per second for 30 seconds. No uplink may be lost. `SSCAC_LOAD_ENDPOINTS`, `SSCAC_LOAD_RATE` and `SSCAC_LOAD_SECONDS` change the numbers |
| `TestRealEngine` | `BLUEPRINT_ENGINE=/path/to/alb-core.js go test ./internal/ac/blueprint -run TestRealEngine -v` | Runs the real blueprint engine against its self-test vector |

Run `TestLoad` when you change the uplink path, the delivery queue or the stores. Run
`TestRealEngine` when you change the blueprint code.

## Smoke test of the programs

The tests above start the code in one process. The smoke test builds the programs and
runs them as you would: simple-sc and simple-ac in a temporary folder, three uplinks from
`sim-bs`, and a check that they reach simple-ac.

```sh
./scripts/smoke.sh
```

```powershell
.\scripts\smoke.ps1
```

It uses the default ports 16107, 17107, 8107 and 8108, so stop other simple-sc and
simple-ac first. To do the same by hand, follow the
[lab shortcut](application-center.md#shortcut-for-a-lab) and the
[getting started guide](getting-started.md).

## Before you open a pull request

- [ ] The quick check passes: `./scripts/check.sh` or `.\scripts\check.ps1`.
- [ ] The smoke test passes when you changed a command, the start, the configuration or a
  listener.
- [ ] Every change of a command, a port or a configuration key is in the README and in
  the guides in `docs`, and you ran every command you changed there.
- [ ] Every change of behaviour on BSSCI or SCACI has an end-to-end test with `sim-bs`, on
  BSSCI 1.0 and 1.1. Never send an operation that the version of the session does not
  define.
- [ ] A new message field is in the schema files in `schemas`, not in code.
- [ ] No real keys, EUIs of real devices or addresses of real installations in code,
  tests or examples. Tests use generated keys.
- [ ] `TestLoad` passes when you changed the uplink path, the delivery queue or a store.
- [ ] A new test waits for a state with a deadline, never with a fixed sleep, and passes
  20 times in a row with `-count=20`.

Releases are also tested on real base stations. That checklist is not part of this
repository.
