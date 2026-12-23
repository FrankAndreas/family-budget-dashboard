#!/usr/bin/env bash
# The contract check of the Go backend: both backends run in their own images (the Python one from backend/Dockerfile, so
# Python's version and the packages are the NAS's) and get the same requests; scripts/contract_session.py says what is
# compared and how.
#   scripts/contract-check.sh
# PYTHON: the Python for the driver and the stand-ins, with the backend's packages (default venv/bin/python);
# PY_IMAGE, GO_IMAGE: images to use instead of building them (built ones are removed at the end); ONLY: some of
# session,swapped,views,crossover,deliberate; KEEP: a folder to keep the backends' logs in.
#
# Nothing goes to another server: the hub, the inventory and the AI service are stand-ins on this machine (the AI's
# behind a proxy that refuses every other address), and the containers are in a network of their own that leads nowhere
# but to this machine, with no published port. All data is invented, in a temporary folder that is removed at the end
# with the containers, the network and the images: backend/data is never touched. Needs openssl.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
prefix="budget-contract-$$"
tmp="" fakes_pid="" built=()

cleanup() {
    docker rm -f "$prefix-py" "$prefix-go" >/dev/null 2>&1 || true
    if [ -n "$fakes_pid" ]; then kill "$fakes_pid" 2>/dev/null || true; wait "$fakes_pid" 2>/dev/null || true; fi
    docker network rm "$prefix" >/dev/null 2>&1 || true
    if [ "${#built[@]}" -gt 0 ]; then docker rmi "${built[@]}" >/dev/null 2>&1 || true; fi
    if [ -n "$tmp" ]; then
        if [ -n "${KEEP:-}" ]; then mkdir -p "$KEEP" && cp "$tmp"/*.log "$tmp"/fakes/*.log "$KEEP" 2>/dev/null || true; fi
        rm -rf "$tmp"
    fi
}
trap cleanup EXIT
trap 'exit 130' INT TERM

py_image="${PY_IMAGE:-}" go_image="${GO_IMAGE:-}"
if [ -z "$py_image" ]; then
    py_image="$prefix-python"
    docker build -q -t "$py_image" "$root/backend" >/dev/null
    built+=("$py_image")
fi
if [ -z "$go_image" ]; then
    go_image="$prefix-go"
    docker build -q -t "$go_image" "$root/backend-go" >/dev/null
    built+=("$go_image")
fi

docker network create --internal "$prefix" >/dev/null
gateway="$(docker network inspect -f '{{(index .IPAM.Config 0).Gateway}}' "$prefix")"
tmp="$(mktemp -d)"
mkdir -p "$tmp/fakes"
read -r fake_port proxy_port < <("$python" -c '
import socket, sys
found = [socket.socket() for _ in range(2)]
for s in found:
    s.bind((sys.argv[1], 0))
print(*(s.getsockname()[1] for s in found))' "$gateway")

session=("$python" -u -B "$root/scripts/contract_session.py")
"${session[@]}" certificate --tmp "$tmp"
"${session[@]}" fakes --gateway "$gateway" --fake-port "$fake_port" --proxy-port "$proxy_port" --tmp "$tmp" \
    >"$tmp/fakes/fakes.log" 2>&1 &
fakes_pid=$!
for _ in $(seq 1 100); do
    if (exec 3<>"/dev/tcp/$gateway/$fake_port") 2>/dev/null; then break; fi
    sleep 0.1
done

status=0
"${session[@]}" run --gateway "$gateway" --network "$prefix" --prefix "$prefix" --tmp "$tmp" \
    --fake-port "$fake_port" --proxy-port "$proxy_port" --python-image "$py_image" --go-image "$go_image" \
    ${ONLY:+--only "$ONLY"} || status=$?

echo "== What went out, and the logs"
if [ -s "$tmp/fakes/refused.log" ]; then
    echo "a backend asked for another server; the proxy refused it:" >&2
    sort "$tmp/fakes/refused.log" | uniq -c >&2
    status=1
fi
secrets='ai-token-invented|inbound-secret-invented|tok-(Anna|Ben|Lia|Tim|Max|Rudi|Vera)|[a-z]+@example\.ch'
for log in "$tmp/py.log" "$tmp/go.log"; do
    [ -f "$log" ] || continue
    if grep -qE "$secrets" "$log"; then
        echo "A SECRET OR ADDRESS IN $(basename "$log"):" >&2
        grep -E "$secrets" "$log" | head -5 >&2
        status=1
    else
        echo "$(basename "$log"): $(wc -l <"$log") lines, no token, secret or address"
    fi
done
echo "The Go backend's warnings and errors (each once):"
grep -E ' (WARN|ERROR) |level=(WARN|ERROR)' "$tmp/go.log" 2>/dev/null \
    | sed -E 's/^[0-9/ T:.+-]+//; s/^time=[^ ]+ //; s/[0-9a-f]{8}-[0-9a-f-]{27}/<id>/g' \
    | sort | uniq -c | sed 's/^/  /' | cut -c1-260 || true

if [ "$status" = 0 ]; then echo "contract ok"; else echo "contract check failed" >&2; fi
exit "$status"
