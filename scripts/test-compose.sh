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
sed -e "s|password_hash: ''|password_hash: '$hash'|" -e 's/username: root/username: admin/' \
    -e 's/:9090/:19090/g' -e 's/":8443"/"127.0.0.1:18443"/g' \
    -e 's/dns.example.com:8443/localhost:18443/' docs/console.yaml > "$work/runtime/config.yaml"
openssl req -x509 -nodes -newkey rsa:2048 -days 1 -subj /CN=localhost \
  -keyout "$work/runtime/privkey.pem" -out "$work/runtime/fullchain.pem" 2>/dev/null
origin=http://127.0.0.1:19090
verify() {
  curl -fsS --retry 10 --retry-delay 1 --retry-connrefused "$origin/" -o "$work/index"
  grep -q 'id="app"' "$work/index"
  printf '{"username":"admin","password":"%s"}' "$password" | curl -fsS -H "Origin: $origin" -H 'Content-Type: application/json' \
    --data-binary @- "$origin/api/v1/login" -o /dev/null
  code=$(curl -ksS -o /dev/null -w '%{http_code}' https://127.0.0.1:18443/dns-query)
  test "$code" = 403
}
compose up --no-build -d
verify
compose up --no-build -d --force-recreate
verify
echo "Console login, credential enforcement and persistence passed."
