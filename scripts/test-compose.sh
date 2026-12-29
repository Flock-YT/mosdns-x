#!/usr/bin/env bash
# Exercise the actual volume layout without touching a developer's runtime/.
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
project="mosdns-test-$$"
export MOSDNS_UID="$(id -u)" MOSDNS_GID="$(id -g)"
export MOSDNS_IMAGE="${1:-mosdns-x:local-check}"
compose() { docker compose -p "$project" -f "$work/compose.yaml" -f "$work/test.yaml" "$@"; }
cleanup() {
  compose down --timeout 10 >/dev/null || true
  rm -r "$work"
}
trap cleanup EXIT
cp compose.yaml "$work/"
printf 'services:\n  mosdns:\n    restart: "no"\n' > "$work/test.yaml"
mkdir -p "$work/runtime/console-data"
password=$(openssl rand -hex 24)
hash=$(printf '%s\n' "$password" | compose run --rm -T --pull never mosdns hash-password --password-stdin)
# Use a local built-in response so this check never contacts an upstream.
sed -e 's/exec: resolve$/exec: _new_empty_response/' -e "s|password_hash: ''|password_hash: '$hash'|" -e 's/username: root/username: admin/' \
    -e 's/:9090/:19090/g' -e 's/":8443"/"127.0.0.1:18443"/g' \
    -e 's/dns.example.com:8443/localhost:18443/' docs/console.yaml > "$work/runtime/config.yaml"
openssl req -x509 -nodes -newkey rsa:2048 -days 1 -subj /CN=localhost \
  -keyout "$work/runtime/privkey.pem" -out "$work/runtime/fullchain.pem" 2>/dev/null
origin=http://127.0.0.1:19090
verify() {
  curl -fsS --retry 10 --retry-delay 1 --retry-connrefused "$origin/" -o "$work/index"
  grep -q 'id="app"' "$work/index"
  code=$(curl -ksS --retry 10 --retry-delay 1 --retry-connrefused -o /dev/null -w '%{http_code}' https://127.0.0.1:18443/dns-query)
  test "$code" = 403
  python3 - "$work" "$origin" 3<<<"$password" <<'PYTEST'
import json, os, ssl, sys, time, urllib.request
from pathlib import Path
from urllib.parse import urlsplit

directory, origin = Path(sys.argv[1]), sys.argv[2]
client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
credentials = {"username": "admin", "password": os.fdopen(3).read().strip()}
login = urllib.request.Request(origin + "/api/v1/login", json.dumps(credentials).encode(),
                               {"Origin": origin, "Content-Type": "application/json"})
with client.open(login, timeout=5) as response:
    cookie = response.headers["Set-Cookie"].split(";", 1)[0]
    session = json.load(response)

def api(path, data=None):
    req = urllib.request.Request(origin + "/api/v1/" + path, data, {
        "Cookie": cookie, "Origin": origin, "Content-Type": "application/json", "X-CSRF-Token": session["csrf"]})
    with client.open(req, timeout=5) as response:
        return json.load(response)

server = session["servers"][0]["serverId"]
marker = directory / "server-id"
if not marker.exists():
    link = api("users", b'{"name":"compose-check"}')["url"]
    # One DNS A question for example.test, sent only to the test listener.
    wire = bytes.fromhex("000001000001000000000000076578616d706c6504746573740000010001")
    tls = ssl.create_default_context(cafile=str(directory / "runtime/fullchain.pem"))
    request = urllib.request.Request("https://localhost:18443" + urlsplit(link).path,
                                     wire, {"Content-Type": "application/dns-message"})
    https = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=tls))
    with https.open(request, timeout=5) as response:
        assert response.status == 200 and response.read()[2] & 128
    marker.write_text(server)
assert marker.read_text() == server
assert [u["name"] for u in api("users")["users"]] == ["compose-check"]
params = f"?from={int(time.time()) - 600}&to={int(time.time()) + 60}&serverId={server}"
assert api("summary" + params)["total"] == 1
rows = api("logs" + params)["items"]
assert len(rows) == 1 and rows[0]["domain"] == "example.test" and rows[0]["serverId"] == server
PYTEST
}
compose up --no-build -d
verify
compose up --no-build -d --force-recreate
verify
echo "Console login, credential enforcement and persistence passed."
