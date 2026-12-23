# Shared by contract-check.sh and measure-memory.sh (sourced, after `set -euo pipefail` and `prefix=...`): both images, a
# network that leads nowhere, a temporary folder and the stand-ins for the hub, the inventory and the AI service.
# Everything is removed at the end; with KEEP set, the logs are copied there first.
# Sets root, python, py_image, go_image, gateway, tmp, fake_port, proxy_port and the command `session`.
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="${PYTHON:-$root/venv/bin/python}"
if ! command -v "$python" >/dev/null; then
    echo "No Python at $python. Set PYTHON to one with the backend's packages (backend/requirements.txt and" \
        "tests/requirements.txt), or make venv/ as README.md says." >&2
    exit 1
fi
python="$(realpath -s "$(command -v "$python")")"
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

