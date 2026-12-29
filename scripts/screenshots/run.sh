#!/usr/bin/env bash
# Pictures for the README: a real, empty UniFi Network controller in a container, with the sidecar replaying the
# repository's documented synthetic fixtures (testdata/PROVENANCE.md). No real switch, access point or network is involved.
# Usage: scripts/screenshots/run.sh <output folder>     Needs Docker, Go, Node and Playwright.
set -euo pipefail
cd "$(dirname "$0")/../.."
out=${1:?output folder}
CONTROLLER_IMAGE=${CONTROLLER_IMAGE:-linuxserver/unifi-network-application:10.6.109}
MONGO_IMAGE=${MONGO_IMAGE:-mongo:8.0}
export UI=https://127.0.0.1:8443 UI_USER=example UI_PASSWORD
UI_PASSWORD=$(openssl rand -hex 16) # a throwaway controller, a throwaway login
dbpass=$(openssl rand -hex 16)
work=$(mktemp -d)
cleanup() {
  [ -z "${sidecar:-}" ] || kill "$sidecar" 2>/dev/null || true
  docker rm -f shots-controller shots-db >/dev/null 2>&1 || true
  docker network rm shots >/dev/null 2>&1 || true
  rm -rf "$work"
}
trap cleanup EXIT

go build -o "$work/controller-sidecar" ./cmd/controller-sidecar
cat > "$work/init.js" <<JS
db.getSiblingDB("admin").createUser({user: "unifi", pwd: "$dbpass", roles: [
  ...["unifi", "unifi_stat", "unifi_audit", "unifi_restore"].map(db => ({role: "dbOwner", db})), {role: "clusterMonitor", db: "admin"}]});
JS
chmod 755 "$work"
docker network create shots >/dev/null
docker run -d --name shots-db --network shots -v "$work/init.js:/docker-entrypoint-initdb.d/init.js:ro" "$MONGO_IMAGE" >/dev/null
docker run -d --name shots-controller --network shots -p 127.0.0.1:8443:8443 -p 127.0.0.1:8080:8080 \
  -e MONGO_USER=unifi -e MONGO_PASS="$dbpass" -e MONGO_HOST=shots-db -e MONGO_PORT=27017 -e MONGO_DBNAME=unifi \
  -e MONGO_AUTHSOURCE=admin "$CONTROLLER_IMAGE" >/dev/null

api() { curl -sk -b "$work/cookies" -c "$work/cookies" -H 'Content-Type: application/json' "$UI$1" "${@:2}"; }
echo "waiting for the controller"
for _ in {1..90}; do api /status | grep -q '"up":true' && break; sleep 2; done
api /status | grep -q '"up":true'
# The first-run wizard's own calls.
api /api/cmd/sitemgr -d "{\"cmd\":\"add-default-admin\",\"name\":\"$UI_USER\",\"email\":\"example@example.invalid\",\"x_password\":\"$UI_PASSWORD\"}" >/dev/null
api /api/set/setting/super_identity -d '{"name":"Example controller"}' >/dev/null
api /api/set/setting/country -d '{"code":"826"}' >/dev/null
api /api/cmd/system -d '{"cmd":"set-installed"}' >/dev/null
sleep 3
api /api/login -d "{\"username\":\"$UI_USER\",\"password\":\"$UI_PASSWORD\"}" | grep -q '"rc":"ok"'

sed 's#http://192.0.2.10:8080#http://127.0.0.1:8080#' config.lab.example.yaml > "$work/lab.yaml"
mkdir -m 700 "$work/state"
(umask 077; openssl rand -base64 32 > "$work/seed")
"$work/controller-sidecar" lab -config "$work/lab.yaml" -fixture testdata/aoscx/synthetic-24sr10.json \
  -clients-fixture testdata/aoscx/synthetic-clients.json -map mapping/cx6300m-24sr10-to-eav-xg-24-poe.yaml \
  -with-ap -mist-fixture testdata/mist -ack-isolated-controller -state-dir "$work/state" -seed-file "$work/seed" \
  -device-ip 192.0.2.21 -ap-ip 192.0.2.50 > "$work/sidecar.log" 2>&1 &
sidecar=$!

devices() { api /api/s/default/stat/device | python3 -c 'import json,sys
for d in json.load(sys.stdin)["data"]: print(d["mac"], d["state"], d["adopted"])'; }
for _ in {1..30}; do [ "$(devices | wc -l)" = 2 ] && break; sleep 2; done
for mac in $(devices | cut -d' ' -f1); do api /api/s/default/cmd/devmgr -d "{\"cmd\":\"adopt\",\"mac\":\"$mac\"}" >/dev/null; done
for _ in {1..60}; do [ "$(devices | grep -c ' 1 True')" = 2 ] && break; sleep 2; done
if [ "$(devices | grep -c ' 1 True')" != 2 ]; then echo "the two devices were not adopted" >&2; tail -20 "$work/sidecar.log" >&2; exit 1; fi
sleep 15 # one more round of informs, so ports and clients are filled in
node scripts/screenshots/capture.js "$out"
