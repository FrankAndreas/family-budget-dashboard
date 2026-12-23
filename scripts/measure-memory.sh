#!/usr/bin/env bash
# The memory both backends use, measured the same way: each in its own image, on fresh data with invented people, at
# rest, and during and 30 s after a receipt photo of 10 MB, a scanned PDF of 5 pages, imports of 1000 rows and the
# export of five years of bookings.
#   scripts/measure-memory.sh
# Per step: what the whole container holds that is its own (anonymous memory and swap, also of Poppler's short
# processes), the most of it during the step (sampled every 10 ms), and the app's own process. The Go backend runs with
# GOMEMLIMIT=64MiB, as compose sets it; MEMORY=256m also limits both containers.
# PYTHON: the Python with the backend's packages (default venv/bin/python); PY_IMAGE, GO_IMAGE: images to use instead
# of building them. The AI and the hub are stand-ins (contract_session.py); the containers are in a network of their own
# that leads nowhere else; they, it, the images built here and the invented files are removed at the end. Needs openssl
# and cgroup v2.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
python="$(realpath -s "${PYTHON:-$root/venv/bin/python}")"
prefix="budget-memory-$$"
tmp="" fakes_pid="" built=()

cleanup() {
    docker rm -f "$prefix-py" "$prefix-go" >/dev/null 2>&1 || true
    if [ -n "$fakes_pid" ]; then kill "$fakes_pid" 2>/dev/null || true; wait "$fakes_pid" 2>/dev/null || true; fi
    docker network rm "$prefix" >/dev/null 2>&1 || true
    if [ "${#built[@]}" -gt 0 ]; then docker rmi "${built[@]}" >/dev/null 2>&1 || true; fi
    if [ -n "$tmp" ]; then rm -rf "$tmp"; fi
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

PYTHONDONTWRITEBYTECODE=1 PYTHONPATH="$root/scripts" "$python" -u - "$gateway" "$prefix" "$tmp" "$fake_port" \
    "$proxy_port" "$py_image" "$go_image" "${MEMORY:-}" <<'PY'
import io
import json
import random
import subprocess
import sys
import threading
import time
from datetime import date, timedelta
from pathlib import Path
from types import SimpleNamespace

from PIL import Image

from contract_stack import Stack

gateway, prefix, tmp, fake_port, proxy_port, py_image, go_image, limit = sys.argv[1:9]
tmp = Path(tmp)
stack = Stack(SimpleNamespace(gateway=gateway, network=prefix, prefix=prefix, tmp=str(tmp), fake_port=int(fake_port),
                              proxy_port=int(proxy_port), python_image=py_image, go_image=go_image))
R = random.Random(1)


def noise(size, sigma):
    return Image.effect_noise(size, sigma)


# A photo just under 10 MiB, of a camera's size
base = Image.merge("RGB", (noise((4000, 3000), 60), Image.linear_gradient("L").resize((4000, 3000)),
                           noise((4000, 3000), 30)))
for quality in range(97, 50, -1):
    out = io.BytesIO()
    base.save(out, "JPEG", quality=quality)
    if len(out.getvalue()) <= 10 * 1024 * 1024:
        break
photo = out.getvalue()
# Five scanned A4 pages at 200 dpi
pages = [noise((1654, 2339), 25 + i) for i in range(5)]
out = io.BytesIO()
pages[0].save(out, "PDF", save_all=True, append_images=pages[1:], resolution=200)
scan = out.getvalue()
print(f"photo {len(photo) / 2**20:.1f} MiB (12 million pixels), scanned PDF {len(scan) / 2**20:.1f} MiB (5 pages)")


def csv_of(year, month):
    lines = ["date,account,category,amount,description,reference"]
    for n in range(1000):
        day = date(year, month, 1) + timedelta(days=n % 28)
        lines.append(f"{day},Konto,{R.choice(['Groceries', 'Dining Out', 'Rent', 'Salary'])},"
                     f"{R.randint(100, 90000) / 100},Erfundener Laden {n % 97},r-{year}-{month}-{n}")
    return ("\n".join(lines) + "\n").encode()


# Six files of 1000 rows over five years
files = [csv_of(year, month) for year, month in ((2022, 1), (2023, 1), (2024, 1), (2025, 1), (2026, 1), (2026, 6))]


def cgroup(name):
    pid = subprocess.run(["docker", "inspect", "-f", "{{.State.Pid}}", name], check=True, capture_output=True,
                         text=True).stdout.strip()
    path = Path(f"/proc/{pid}/cgroup").read_text().strip().split("::")[1]
    return Path("/sys/fs/cgroup" + path), pid


class Memory:
    def __init__(self, name):
        self.group, self.pid = cgroup(name)
        self.peak = 0
        self.on = True
        self.thread = threading.Thread(target=self.sample, daemon=True)
        self.thread.start()

    def now(self):
        stat = dict(line.split() for line in (self.group / "memory.stat").read_text().splitlines())
        try:
            swap = int((self.group / "memory.swap.current").read_text())
        except OSError:
            swap = 0
        return (int(stat["anon"]) + swap) / 2**20

    def process(self):
        status = dict(line.split(":", 1) for line in Path(f"/proc/{self.pid}/status").read_text().splitlines())
        kib = lambda key: int(status.get(key, "0 kB").split()[0])
        return (kib("VmRSS") + kib("VmSwap")) / 1024

    def sample(self):
        while self.on:
            self.peak = max(self.peak, self.now())
            time.sleep(0.01)

    def show(self, when, took=None):
        time_text = f", {took:.2f} s" if took is not None else ""
        print(f"  {when:<28} own {self.now():6.1f} MiB, most {max(self.peak, self.now()):6.1f} MiB, "
              f"process with mapped files {self.process():6.1f} MiB{time_text}")
        self.peak = 0


def measure(side, title):
    stack.ctl("clear")
    stack.ctl("add", name="Anna", role="PARENT", access=1, language="en", theme="aurora")
    answer = {"shop": "Laden", "date": "2026-10-01", "total": 1, "items": []}
    stack.ai(answer=json.dumps(answer))
    stack.start(side, tmp / f"data-{side}")
    name = stack.names[side]
    if limit:
        subprocess.run(["docker", "update", "--memory", limit, "--memory-swap", limit, name], check=True,
                       capture_output=True)
    memory = Memory(name)
    print(title)
    time.sleep(10)
    memory.show("at rest, fresh start")

    def call(method, path, **kw):
        r = stack.http.request(method, stack.base[side] + "/api/v1" + path,
                               headers={"Authorization": "Bearer tok-Anna"}, **kw)
        if r.status_code != 200:
            raise SystemExit(f"{side} {method} {path}: {r.status_code} {r.text[:300]}")
        return r

    call("GET", "/me")
    call("POST", "/accounts", json={"name": "Konto", "type": "BANK"})
    memory.show("after a login")

    def step(what, work):
        memory.peak = 0
        began = time.monotonic()
        work()
        memory.show(f"{what}: right after", time.monotonic() - began)
        time.sleep(30)
        memory.show(f"{what}: 30 s later")

    step("10 MB photo, read", lambda: call("POST", "/receipts/read", files={"file": ("p.jpg", photo)}))

    def scanned_photo():
        made = call("POST", "/inbox/photos", files={"file": ("p.jpg", photo)}).json()
        for _ in range(600):
            if all(p["read_state"] == "read" for p in call("GET", "/inbox/photos").json()):
                break
            time.sleep(0.05)
        call("GET", f"/inbox/photos/{made['id']}/thumbnail")

    step("10 MB photo, inbox", scanned_photo)
    step("scanned 5-page PDF", lambda: call("POST", "/receipts/read", files={"file": ("s.pdf", scan)}))

    def one_import():
        call("POST", "/import/preview", files={"file": ("a.csv", files[0])})
        call("POST", "/import", files={"file": ("a.csv", files[0])})

    step("import of 1000 rows", one_import)

    def more():
        for data in files[1:]:
            call("POST", "/import", files={"file": ("a.csv", data)})

    step("5 more imports of 1000", more)

    def export():
        r = call("GET", "/export/analysis.zip")
        print(f"  (the export: {len(r.content) / 1024:.0f} KiB, {len(files) * 1000} bookings over five years)")

    step("export of five years", export)
    memory.show("at the end")
    memory.on = False
    memory.thread.join()
    stack.stop(side)
    stack.take("ai")


try:
    measure("py", "Python")
    measure("go", "Go, GOMEMLIMIT=64MiB")
finally:
    stack.stop_all()
PY
