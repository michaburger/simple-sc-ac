#!/bin/sh
# Smoke test of the binaries: builds them, starts simple-sc and simple-ac in a temporary
# folder, and sends three uplinks with sim-bs. Passes when the uplinks reach simple-ac.
# Uses the default ports 16107, 17107, 8107 and 8108. See docs/testing.md.
set -eu
cd "$(dirname "$0")/.."
go build -o bin/ ./cmd/...
dir=$(mktemp -d)
pids=""
cleanup() {
	[ -n "$pids" ] && kill $pids 2>/dev/null || true
	wait 2>/dev/null || true
	rm -rf "$dir"
}
trap cleanup EXIT
fail() {
	echo "smoke test failed: $1"
	tail -n 20 "$dir"/*.log 2>/dev/null || true
	exit 1
}
# until <what> <command>: retries the command for up to 10 seconds
until_ok() {
	what=$1
	shift
	for _ in $(seq 40); do
		if "$@" >/dev/null 2>&1; then return 0; fi
		sleep 0.25
	done
	fail "$what"
}

ep=02-00-00-00-00-00-00-01
key=000102030405060708090A0B0C0D0E0F # generated, not a device key
# the lab shortcut of docs/application-center.md
eui=$(SSCAC_DATA_DIR="$dir/ac" ./bin/simple-ac sc list 2>"$dir/setup.log" | head -1 | awk '{print $NF}')
SSCAC_DATA_DIR="$dir/sc" ./bin/simple-sc ac add -eui "$eui" -address 127.0.0.1:17107 -sc-name lab -out "$dir/bundle.json" >>"$dir/setup.log" 2>&1 || fail "simple-sc ac add"
SSCAC_DATA_DIR="$dir/ac" ./bin/simple-ac sc add "$dir/bundle.json" >>"$dir/setup.log" 2>&1 || fail "simple-ac sc add"

SSCAC_DATA_DIR="$dir/sc" SSCAC_BSSCI_UNKNOWN_BASE_STATIONS=accept ./bin/simple-sc >"$dir/sc.log" 2>&1 &
pids="$pids $!"
SSCAC_DATA_DIR="$dir/ac" ./bin/simple-ac >"$dir/ac.log" 2>&1 &
pids="$pids $!"
until_ok "simple-ac did not connect" sh -c 'curl -sf localhost:8108/api/servicecenters | grep -q "\"connected\": *true"'

curl -sf -X POST localhost:8108/api/endpoints -d "{\"epEui\":\"$ep\",\"nwkKey\":\"$key\"}" >/dev/null || fail "end-point not added"
until_ok "end-point not registered" sh -c "curl -sf localhost:8107/api/endpoints/$ep | grep -q registered"
./bin/sim-bs -data "$dir/sc" -ep "$ep:$key" -uplinks 3 || fail "sim-bs"
until_ok "uplinks did not reach simple-ac" sh -c "curl -sf 'localhost:8108/api/uplinks?limit=1' | grep -q '\"packetCnt\": *3'"
echo "smoke test passed: 3 uplinks from sim-bs reached simple-ac"
