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
mkdir -p "$work/runtime/console-data" "$work/runtime/runtime-data"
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

def api(path, data=None, method=None):
    req = urllib.request.Request(origin + "/api/v1/" + path, data, {
        "Cookie": cookie, "Origin": origin, "Content-Type": "application/json", "X-CSRF-Token": session["csrf"]}, method=method)
    with client.open(req, timeout=5) as response:
        return json.load(response)

server = session["servers"][0]["serverId"]
marker = directory / "server-id"
status = api("settings/runtime-logs")
if not marker.exists():
    update = dict(enabled=True, retentionDays=14, maxSizeMiB=64, version=status["version"])
    assert api("settings/runtime-logs", json.dumps(update).encode(), "PUT")["active"]["retentionDays"] == 14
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
    (directory / "query-path").write_text(urlsplit(link).path)
else:
    assert status["active"]["retentionDays"] == 14
    assert len(api("runtime-logs?q=starting%20web%20console")["items"]) >= 2
assert "retention_days: 14" in (directory / "runtime/runtime-data/settings.yaml").read_text()
assert marker.read_text() == server
assert [u["name"] for u in api("users")["users"]] == ["compose-check"]
params = f"?from={int(time.time()) - 600}&to={int(time.time()) + 60}&serverId={server}"
expected = 2 if (directory / "dns-only-query").exists() else 1
assert api("summary" + params)["total"] == expected
rows = api("logs" + params)["items"]
assert len(rows) == expected and all(row["domain"] == "example.test" and row["serverId"] == server for row in rows)
PYTEST
}
compose up --no-build -d
verify
cp "$work/runtime/config.yaml" "$work/web.yaml"
printf '\nmode: dns_only\n' >> "$work/runtime/config.yaml"
compose up --no-build -d --force-recreate
code=$(curl -ksS --retry 10 --retry-delay 1 --retry-connrefused -o /dev/null -w '%{http_code}' https://127.0.0.1:18443/dns-query)
test "$code" = 403
if curl -s --max-time 2 "$origin/" -o /dev/null; then
  echo "Unexpected management listener in dns_only" >&2
  exit 1
fi
python3 - "$work" <<'PYTEST'
import ssl, sys, urllib.request
from pathlib import Path
directory = Path(sys.argv[1])
wire = bytes.fromhex("000001000001000000000000076578616d706c6504746573740000010001")
tls = ssl.create_default_context(cafile=str(directory / "runtime/fullchain.pem"))
request = urllib.request.Request("https://localhost:18443" + (directory / "query-path").read_text(),
                                 wire, {"Content-Type": "application/dns-message"})
client = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPSHandler(context=tls))
with client.open(request, timeout=5) as response:
    assert response.status == 200 and response.read()[2] & 128
(directory / "dns-only-query").touch()
PYTEST
cp "$work/web.yaml" "$work/runtime/config.yaml"
compose up --no-build -d --force-recreate
verify
echo "Console login, DNS-only isolation, credentials and persistence passed."
