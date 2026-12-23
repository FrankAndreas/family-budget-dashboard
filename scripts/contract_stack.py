"""What scripts/contract_session.py stands on: the stand-ins (hub, inventory, AI), the two backends' containers and the
comparison of their answers, rows and files. See contract-check.sh.

Compared are the status, the headers in HEADERS, the body (JSON by its values: 4 and 4.0 are one number, as the spec
allows, and are counted; false is not 0; other text byte for byte; a ZIP by its files), after every change every row of
every table and the receipt and inbox files. Ids are random: a pair is bound where it first appears and must then stay.
A time a request made may differ by 90 s, in its value only: its layout must be the same. In the export that holds only
where each backend made its own data; with the same data the files must be equal byte for byte. A 422 is compared by its status only, and Go's must not repeat a value
that was sent.
"""

import io
import itertools
import json
import os
import random
import re
import shutil
import sqlite3
import ssl
import subprocess
import sys
import threading
import time
import urllib.parse
import uuid
import zipfile
from collections import Counter
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import httpx

ROOT = Path(__file__).resolve().parent.parent
UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
TIME = re.compile(r"^\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(\.\d{1,6})?(Z|\+00:00)?$")
STAMP = re.compile(r"\d{4}-\d\d-\d\d[T ]\d\d:\d\d(?::\d\d(?:\.\d+)?)?(?:Z|\+00:00)?")  # a time within a line
HEADERS = (
    "content-type", "content-disposition", "www-authenticate", "x-hub-renew", "x-content-type-options", "cache-control",
    "location", "access-control-allow-origin", "access-control-allow-methods", "access-control-allow-headers",
    "accept-ranges",
)
INBOUND = "inbound-secret-invented"
TOKEN = "ai-token-invented"
PRODUCT = {"py": "1001", "go": "1002"}


# --- the stand-ins ----------------------------------------------------------------------------------------------------


def fakes(host, port, proxy_port, folder):
    """The hub (the client's own fake), the inventory and the AI service behind a proxy, controlled by /ctl/."""
    from family_hub_client import HubClient
    from family_hub_client.fake import FakeHub

    hub = FakeHub(HubClient(default_app_key="budget"))
    state = {"down": False, "ai": {"status": 200, "answer": "{}"}, "inv": {"status": 200}}
    asked = {"ai": [], "inv": []}
    lock = threading.Lock()

    class Quiet(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *args):
            pass

        def send(self, status, raw, more=None):
            self.send_response(status)
            headers = {"Content-Type": "application/json", "Content-Length": str(len(raw)), **(more or {})}
            for name, value in headers.items():
                self.send_header(name, value)
            self.end_headers()
            self.wfile.write(raw)

        def body(self):
            return self.rfile.read(int(self.headers.get("Content-Length") or 0))

    class Plain(Quiet):
        def do_GET(self):
            url = urllib.parse.urlsplit(self.path)
            q = dict(urllib.parse.parse_qsl(url.query))
            if url.path.startswith("/ctl/"):
                what = url.path[5:]
                if what == "add":
                    hub.add(q["name"], q["role"], access=q["access"] == "1", language=q["language"], theme=q["theme"])
                elif what == "remove":
                    hub.remove_access(q["name"])
                elif what == "back":
                    hub.give_access(q["name"])
                elif what == "lang":
                    hub.set_language(q["name"], q["language"])
                elif what == "role":
                    hub.set_role(q["name"], q["role"])
                elif what == "rename":
                    hub.rename(q["name"], q["to"])
                elif what == "renew":
                    hub.renewing = set(filter(None, q["names"].split(",")))
                elif what == "down":
                    state["down"] = q["on"] == "1"
                elif what == "clear":
                    hub.people.clear(), hub.access.clear(), hub.renewing.clear()
                    hub._next_id = 1
                elif what == "take":
                    with lock:
                        raw = json.dumps(asked[q["of"]]).encode()
                        asked[q["of"]].clear()
                    return self.send(200, raw)
                return self.send(200, b"{}")
            if url.path == "/health":
                return self.send(200, b"{}")
            if url.path == "/api/budget-links":
                with lock:
                    asked["inv"].append({"path": self.path, "authorization": self.headers.get("Authorization")})
                mode = state["inv"]
                if mode.get("sleep"):
                    time.sleep(mode["sleep"])
                more = {"Location": "http://example.test/"} if 300 <= mode["status"] < 400 else None
                raw = mode.get("raw", '{"visible": [{"id": "t1", "name": "Invented drill"}], "hidden": 2}')
                return self.send(mode["status"], raw.encode(), more)
            if state["down"]:
                return self.send(503, b"{}")
            headers = {k.title(): v for k, v in self.headers.items()}
            status, body = hub(self.path, headers)
            self.send(status, json.dumps(body).encode())

        def do_POST(self):
            if self.path == "/ctl/ai":
                state["ai"] = json.loads(self.body())
            elif self.path == "/ctl/inv":
                state["inv"] = json.loads(self.body())
            self.send(200, b"{}")

    class Ai(Quiet):
        def do_POST(self):
            body = self.body().decode("utf-8", "surrogateescape")
            with lock:
                headers = {k.lower(): v for k, v in self.headers.items()}
                asked["ai"].append({"path": self.path, "headers": headers, "body": body})
            mode = state["ai"]
            if mode.get("sleep"):
                time.sleep(mode["sleep"])
            status = 400 if mode.get("no_schema") and "response_format" in body else mode.get("status", 200)
            if status != 200:
                return self.send(status, b'{"error": "invented refusal"}')
            if "raw" in mode:
                return self.send(200, mode["raw"].encode())
            message = {"role": "assistant", "content": mode["answer"]}
            self.send(200, json.dumps({"id": "x", "choices": [{"index": 0, "message": message}]}).encode())

    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.load_cert_chain(f"{folder}/ca.pem", f"{folder}/key.pem")

    class Proxy(Quiet):
        def do_CONNECT(self):
            if self.path != "api.infomaniak.com:443":
                with open(f"{folder}/refused.log", "a") as out:
                    out.write(self.path + "\n")
                return self.send(403, b"{}")
            self.send_response(200)
            self.end_headers()
            try:
                secured = context.wrap_socket(self.connection, server_side=True)
                Ai(secured, self.client_address, self.server)
            except (ssl.SSLError, OSError) as error:
                print("proxy:", type(error).__name__, error, file=sys.stderr)
            self.close_connection = True

    proxy = ThreadingHTTPServer((host, proxy_port), Proxy)
    threading.Thread(target=proxy.serve_forever, daemon=True).start()
    ThreadingHTTPServer((host, port), Plain).serve_forever()


def certificate(folder):
    subprocess.run(
        ["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "2", "-subj", "/CN=api.infomaniak.com",
         "-addext", "subjectAltName=DNS:api.infomaniak.com",
         "-addext", "keyUsage=critical,digitalSignature,keyEncipherment,keyCertSign",
         "-addext", "extendedKeyUsage=serverAuth",
         "-keyout", f"{folder}/key.pem", "-out", f"{folder}/ca.pem"],
        check=True, capture_output=True,
    )


# --- the backends -----------------------------------------------------------------------------------------------------


class Stack:
    """The two containers. A side is "py" or "go"; each mounts the folder it is started on as /data."""

    def __init__(self, a):
        self.a = a
        self.tmp = Path(a.tmp)
        self.control = f"http://{a.gateway}:{a.fake_port}"
        self.http = httpx.Client(timeout=90, trust_env=False,
                                 limits=httpx.Limits(max_keepalive_connections=0))
        self.base = {}
        self.folder = {}
        self.names = {side: f"{a.prefix}-{side}" for side in ("py", "go")}
        self.settings = {}
        self.ran = []  # what each side ran, for the report

    def ctl(self, what, **query):
        self.http.get(f"{self.control}/ctl/{what}", params=query).raise_for_status()

    def take(self, of):
        return self.http.get(f"{self.control}/ctl/take", params={"of": of}).json()

    def ai(self, **mode):
        self.http.post(f"{self.control}/ctl/ai", json={"status": 200, "answer": "{}", **mode}).raise_for_status()

    def inv(self, **mode):
        self.http.post(f"{self.control}/ctl/inv", json={"status": 200, **mode}).raise_for_status()

    def start(self, side, folder, image_of=None, **settings):
        """Starts side's container on folder. image_of: which backend runs there (default: side)."""
        kind = image_of or side
        folder = Path(folder)
        folder.mkdir(parents=True, exist_ok=True)
        a = self.a
        env = {
            "DATABASE_URL": "sqlite:////data/budget.db",
            "HUB_URL": self.control, "HUB_PUBLIC_URL": "https://home.local.example.test",
            "INVENTORY_URL": self.control, "INVENTORY_PUBLIC_URL": "https://inventar.local.example.test",
            "DEFAULT_LANGUAGE": "de", "INBOUND_SECRET": INBOUND, "INFOMANIAK_AI_TOKEN": TOKEN,
            "INFOMANIAK_AI_PRODUCT_ID": PRODUCT[kind], "RECEIPT_AI_READS_PER_HOUR": "500",
            "CORS_ORIGINS": "http://localhost:3000",
            "HTTPS_PROXY": f"http://{a.gateway}:{a.proxy_port}", "https_proxy": f"http://{a.gateway}:{a.proxy_port}",
            "NO_PROXY": a.gateway, "no_proxy": a.gateway, "SSL_CERT_FILE": "/etc/proof-ca.pem",
            "GOMEMLIMIT": "64MiB",
            **self.settings, **settings,
        }
        name = self.names[side]
        options = []
        for key, value in env.items():
            options += ["-e", f"{key}={value}"]
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)
        subprocess.run(
            ["docker", "run", "-d", "--name", name, "--network", a.network, "--user", f"{os.getuid()}:{os.getgid()}",
             "-v", f"{folder}:/data", "-v", f"{a.tmp}/fakes/ca.pem:/etc/proof-ca.pem:ro", *options,
             a.python_image if kind == "py" else a.go_image],
            check=True, capture_output=True,
        )
        address = subprocess.run(
            ["docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name],
            check=True, capture_output=True, text=True,
        ).stdout.strip()
        self.base[side] = f"http://{address}:8000"
        self.folder[side] = folder
        for _ in range(300):
            try:
                if self.http.get(self.base[side] + "/health").status_code == 200:
                    return
            except httpx.HTTPError:
                pass
            state = subprocess.run(["docker", "inspect", "-f", "{{.State.Running}}", name],
                                   capture_output=True, text=True).stdout.strip()
            if state != "true":  # it gave up: waiting longer won't help
                break
            time.sleep(0.2)
        raise SystemExit(f"{name} does not answer:\n{self.logs(side)[-3000:]}")

    def logs(self, side):
        done = subprocess.run(["docker", "logs", self.names[side]], capture_output=True, text=True, errors="replace")
        return done.stdout + done.stderr

    def stop(self, side, kill=False):
        if side not in self.base:
            return
        name = self.names[side]
        subprocess.run(["docker", "kill" if kill else "stop", name], capture_output=True)
        with (self.tmp / f"{side}.log").open("a") as out:
            out.write(self.logs(side))
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)
        del self.base[side]

    def stop_all(self):
        for side in list(self.base):
            self.stop(side)


# --- the comparison ---------------------------------------------------------------------------------------------------


class Diff(Exception):
    pass


class Compare:
    """One session against both: ids bound in pairs, differences collected."""

    def __init__(self, stack, name, messages, routes):
        self.stack = stack
        self.name = name
        self.messages = messages
        self.routes = routes  # [(method, template, regex)]
        self.p2g, self.g2p = {}, {}
        self.diffs = []
        self.stats = Counter()
        self.met_routes = Counter()
        self.met = {}  # message key -> set of languages
        self.step = ""
        self.check_rows = True
        self.own_ids = True  # each backend made its own ids (not so when both read the same data)

    # ids and values

    def bind(self, p, g, where):
        if self.p2g.get(p, g) != g or self.g2p.get(g, p) != p:
            raise Diff(f"{where}: ids {p} / {g}, bound {self.p2g.get(p)} / {self.g2p.get(g)}")
        self.p2g[p], self.g2p[g] = g, p

    @staticmethod
    def made_now(p, g):
        """Whether two different times are each backend's own "now": written alike, under 90 s apart and near now."""
        if re.sub(r"\d", "0", p) != re.sub(r"\d", "0", g):
            return False
        try:
            x, y = (datetime.fromisoformat(t) for t in (p, g))
        except ValueError:
            return False
        x, y = (t if t.tzinfo else t.replace(tzinfo=timezone.utc) for t in (x, y))
        return abs(x - y) < timedelta(seconds=90) and abs(x - datetime.now(timezone.utc)) < timedelta(hours=3)

    def go_text(self, text):
        return UUID.sub(lambda m: self.p2g.get(m[0], m[0]), text)

    def py_text(self, text):
        return UUID.sub(lambda m: self.g2p.get(m[0], m[0]), text)

    def text(self, p, g, where):
        if p == g:
            return
        a, b = UUID.findall(p), UUID.findall(g)
        if a and UUID.sub("#", p) == UUID.sub("#", g):
            for x, y in zip(a, b):
                self.bind(x, y, where)
            return
        if TIME.match(p) and TIME.match(g) and self.made_now(p, g):
            return
        raise Diff(f"{where}: {p!r:.300} / {g!r:.300}")

    def value(self, p, g, where=""):
        if isinstance(p, dict) and isinstance(g, dict):
            if where.endswith((".shares", ".totals", ".split_shares")):  # keyed by ids, and the order counts
                if len(p) != len(g):
                    raise Diff(f"{where}: {p} / {g}")
                for (k, v), (k2, w) in zip(p.items(), g.items()):
                    self.text(k, k2, where)
                    self.value(v, w, where + "[]")
                return
            if list(p) != list(g) and set(p) != set(g):
                p_keys = {self.p2g.get(k, k) for k in p}
                if p_keys != set(g):
                    raise Diff(f"{where}: keys only Python {set(p) - set(g)}, only Go {set(g) - set(p)}")
                for k in p:
                    self.value(p[k], g[self.p2g.get(k, k)], f"{where}.{k}")
                return
            for k in p:
                self.value(p[k], g[k], f"{where}.{k}")
        elif isinstance(p, list) and isinstance(g, list):
            if len(p) != len(g):
                raise Diff(f"{where}: {len(p)} / {len(g)} entries: {p!r:.300} / {g!r:.300}")
            for i, (x, y) in enumerate(zip(p, g)):
                self.value(x, y, f"{where}[{i}]")
        elif isinstance(p, str) and isinstance(g, str):
            self.text(p, g, where)
        elif isinstance(p, bool) or isinstance(g, bool) or p is None or g is None:
            if p is not g:
                raise Diff(f"{where}: {p!r} / {g!r}")
        elif isinstance(p, (int, float)) and isinstance(g, (int, float)):
            if p != g:
                raise Diff(f"{where}: {p!r} / {g!r}")
            if type(p) is not type(g):
                self.stats["numbers answered as 4 by one and 4.0 by the other"] += 1
        elif p != g:
            raise Diff(f"{where}: {p!r:.300} / {g!r:.300}")

    # refusals met

    def seen(self, body):
        def strings(x):
            if isinstance(x, str):
                yield x
            elif isinstance(x, dict):
                for v in x.values():
                    yield from strings(v)
            elif isinstance(x, list):
                for v in x:
                    yield from strings(v)

        def note(text):
            found = [(key, lang) for key, lang, pattern in self.messages if pattern.fullmatch(text)]
            for key, lang in found:
                self.met.setdefault(key, set()).add(lang)
            return found

        for text in strings(body):
            for key, lang in note(text):
                if key == "used_by":  # "Used by 1 budget, 2 items and 1 article rule": the parts and the "and" too
                    listed = text.split(" ", 2)[-1]  # past "Used by" or "Verwendet von"
                    joint = " and " if lang == "en" else " und "
                    if joint in listed:
                        self.met.setdefault("list_and", set()).add(lang)
                    for part in re.split(f", |{joint}", listed):
                        note(part)

    # requests

    def fail(self, what, detail):
        self.diffs.append(f"[{self.name}] {self.step} {what}: {detail}")
        print("DIFF", self.diffs[-1][:700], flush=True)

    def send(self, side, method, path, token, headers, kw):
        head = {"Accept-Language": self.lang, **(headers or {})}  # as a browser does
        if token:
            head.setdefault("Authorization", f"Bearer {token}")
        return self.stack.http.request(method, self.stack.base[side] + path, headers=head, **kw)

    def req(self, who, method, path, json_=None, files=None, data=None, headers=None, expect=None, raw=None,
            query=None, rows=None):
        """The same request to both. path without /api/v1 unless it starts with "//" (then the root's). Python's
        ids; Go gets its own. Returns Python's JSON (or bytes)."""
        full = path[1:] if path.startswith("//") else "/api/v1" + path
        token = f"tok-{who}" if who else None
        kw_p, kw_g = {}, {}
        sent = []
        if json_ is not None:
            body = json.dumps(json_)
            kw_p["content"], kw_g["content"] = body, self.go_text(body)
            headers = {"Content-Type": "application/json", **(headers or {})}
            sent = json_
        if raw is not None:
            kw_p["content"] = kw_g["content"] = raw
        if files is not None:
            kw_p["files"] = files
            kw_g["files"] = {k: (v[0], self.go_bytes(v[1]), *v[2:]) for k, v in files.items()}
        if data is not None:
            kw_p["data"] = data
            kw_g["data"] = {k: self.go_text(v) for k, v in data.items()}
        if query is not None:
            kw_p["params"] = query
            kw_g["params"] = {k: self.go_text(str(v)) for k, v in query.items()}
        p = self.send("py", method, full, token, headers, kw_p)
        g = self.send("go", method, self.go_text(full), token, headers, kw_g)
        self.stats["requests"] += 1
        route = next((t for m, t, r in self.routes if m == method and r.fullmatch(full.split("?")[0])), None)
        if route:
            self.met_routes[(method, route)] += 1
        label = f"{who} {method} {full} {json.dumps(json_)[:300] if json_ is not None else ''} {data or ''}"
        if expect is not None and p.status_code != expect:
            self.fail("SCRIPT " + label, f"expected {expect}, Python answered {p.status_code} {p.text[:300]}")
        result = self.answers(label, p, g, sent)
        if (self.check_rows if rows is None else rows) and method not in ("GET", "HEAD", "OPTIONS"):
            self.rows(label)
        return result

    def go_bytes(self, content):
        if isinstance(content, bytes) and UUID.search(content.decode("latin-1")):
            return self.go_text(content.decode("latin-1")).encode("latin-1")
        return content

    def answers(self, label, p, g, sent):
        body = None
        try:
            if p.status_code != g.status_code:
                raise Diff(f"status {p.status_code} {p.text[:300]} / {g.status_code} {g.text[:300]}")
            self.stats[f"status {p.status_code}"] += 1
            for name in HEADERS:
                a, b = p.headers.get(name), g.headers.get(name)
                if name == "content-type" and a and b:
                    a, b = (v.replace(" ", "").lower() for v in (a, b))
                if (a is None) != (b is None):
                    raise Diff(f"header {name}: {a!r} / {b!r}")
                if a is not None:
                    self.text(a, b, f"header {name}")
            kind = p.headers.get("content-type", "")
            if p.status_code == 422:
                pj, gj = p.json(), g.json()
                if type(pj.get("detail")) is not type(gj.get("detail")):
                    raise Diff(f"422 detail: {pj} / {gj}")
                if isinstance(pj.get("detail"), str):
                    body = pj
                    self.value(pj, gj, "body")
                leaked = [s for s in self.marks(sent) if s in g.text]
                if leaked:
                    raise Diff(f"Go's 422 repeats what was sent: {leaked} in {g.text[:300]}")
            elif kind.startswith("application/json"):
                body, other = p.json(), g.json()
                if self.own_ids and isinstance(body, list) and label.split(" ")[2].endswith("/wishes"):
                    # Listed by owner's id: ids are each backend's own (the same data is compared in `views`)
                    body, other = (sorted(x, key=lambda w: w["name"]) for x in (body, other))
                self.value(body, other, "body")
            elif kind.startswith("application/zip"):
                self.zips(p.content, g.content)
            elif kind.startswith("image/jpeg") and "thumbnail" in label:
                self.pictures(p.content, g.content)
            elif kind.startswith("text/"):
                if p.content != self.py_text(g.text).encode():
                    raise Diff(f"body: {p.content[:300]!r} / {g.content[:300]!r}")
            elif p.content != g.content:
                raise Diff(f"body: {len(p.content)} bytes {p.content[:100]!r} / {len(g.content)} {g.content[:100]!r}")
        except Diff as error:
            self.fail(label, str(error))
        except ValueError as error:
            self.fail(label, f"unreadable answer: {error} {p.text[:200]} / {g.text[:200]}")
        if body is None:
            try:
                return p.json()
            except ValueError:
                return p.content
        self.seen(body)
        return body

    @staticmethod
    def marks(sent):
        """Long invented strings of a request: a 422 must not repeat them."""
        found = []

        def walk(x):
            if isinstance(x, str) and len(x) > 7 and x.startswith("secret"):
                found.append(x)
            elif isinstance(x, dict):
                for v in x.values():
                    walk(v)
            elif isinstance(x, list):
                for v in x:
                    walk(v)

        walk(sent)
        return found

    def zips(self, p, g):
        a, b = zipfile.ZipFile(io.BytesIO(p)), zipfile.ZipFile(io.BytesIO(g))
        if a.namelist() != b.namelist():
            raise Diff(f"ZIP names: {a.namelist()} / {b.namelist()}")
        for name in a.namelist():
            raw, other = a.read(name), b.read(name)
            if raw == other:
                self.stats["export files equal"] += 1
                continue
            x = raw.decode("utf-8", "surrogateescape")
            y = self.py_text(other.decode("utf-8", "surrogateescape"))
            if self.own_ids and name.endswith("wishes.csv"):
                x, y = ("\n".join(sorted(t.split("\n"), key=lambda line: line.partition(",")[2])) for t in (x, y))
            if self.own_ids and name.endswith("transactions.csv"):
                x, y = map(self.ties_by_content, (x, y))
            lines, others = x.split("\n"), y.split("\n")
            if len(lines) != len(others):
                raise Diff(f"ZIP {name}: {len(lines)} / {len(others)} lines")
            for i, (m, n) in enumerate(zip(lines, others)):
                if m == n:
                    continue
                # With the same data nothing may differ; with own data only the times the requests made
                times = list(zip(STAMP.findall(m), STAMP.findall(n)))
                if not (self.own_ids and STAMP.sub("#", m) == STAMP.sub("#", n)
                        and all(t == u or self.made_now(t, u) for t, u in times)):
                    raise Diff(f"ZIP {name} line {i}: {m!r} / {n!r}")
                self.stats["export lines accepted: times of creation differ"] += 1
            if not self.own_ids:
                raise Diff(f"ZIP {name}: other bytes: {len(raw)} / {len(other)}")
            self.stats["export files equal"] += 1

    @staticmethod
    def ties_by_content(text):
        """transactions.csv is listed by date: bookings of one time come in the order of their ids, which are each
        backend's own. Only those runs are put in the order of their other values. Bookings made just now (no date sent)
        are one run: two of them may fall into one second on one side and not on the other."""
        def when(line):
            cell = line.split(",")[1:2]
            try:
                made = datetime.fromisoformat(cell[0])
                made = made if made.tzinfo else made.replace(tzinfo=timezone.utc)
            except (IndexError, ValueError):
                return cell
            return "now" if abs(made - datetime.now(timezone.utc)) < timedelta(hours=3) else cell

        def rest(line):
            return UUID.sub("#", STAMP.sub("#", line))

        return "\n".join(line for _, run in itertools.groupby(text.split("\n"), key=when)
                         for line in sorted(run, key=rest))

    def pictures(self, p, g):
        def size(data):
            i = 2
            while i < len(data):
                marker, length = data[i + 1], int.from_bytes(data[i + 2 : i + 4], "big")
                if marker in (0xC0, 0xC2):
                    return int.from_bytes(data[i + 7 : i + 9], "big"), int.from_bytes(data[i + 5 : i + 7], "big")
                i += 2 + length

        if size(p) != size(g):
            raise Diff(f"thumbnail size: {size(p)} / {size(g)}")

    # the databases and files

    def connect(self, side):
        path = self.stack.folder[side] / "budget.db"
        con = sqlite3.connect(f"file:{path}?mode=ro", uri=True, timeout=10)
        con.row_factory = sqlite3.Row
        return con

    def select(self, sql, *args):
        """Rows of Python's database: where the session finds ids."""
        con = self.connect("py")
        try:
            return [dict(r) for r in con.execute(sql, args)]
        finally:
            con.close()

    def rows(self, label="", once=False):
        con_p, con_g = self.connect("py"), self.connect("go")
        try:
            tables = [r[0] for r in con_p.execute(
                "select name from sqlite_master where type='table' and name not like 'sqlite%' order by name")]
            other = [r[0] for r in con_g.execute(
                "select name from sqlite_master where type='table' and name not like 'sqlite%' order by name")]
            if tables != other:
                raise Diff(f"tables {tables} / {other}")
            # link tables last: their ids are bound by the tables they point to
            tables.sort(key=lambda t: (t.endswith("_tags"), t == "transaction_items", t != "users", t))
            for table in tables:
                p, g = ([dict(r) for r in c.execute(f"select * from {table} order by rowid")] for c in (con_p, con_g))
                if len(p) != len(g):
                    raise Diff(f"table {table}: {len(p)} / {len(g)} rows\n  {p[-3:]}\n  {g[-3:]}")
                if table.endswith("_tags"):
                    a = sorted(tuple(str(self.p2g.get(v, v)) for v in r.values()) for r in p)
                    if a != sorted(tuple(str(v) for v in r.values()) for r in g):
                        raise Diff(f"table {table}")
                    continue
                if table == "transaction_items":
                    p.sort(key=lambda r: (r["transaction_id"], r["position"]))
                    g.sort(key=lambda r: (self.g2p.get(r["transaction_id"], r["transaction_id"]), r["position"]))  # an unbound id is the same data
                if table == "article_rule_suggestions" or table == "article_rules":
                    p.sort(key=lambda r: r["name_key"])
                    g.sort(key=lambda r: r["name_key"])
                for x, y in zip(p, g):
                    for k in x:
                        if type(x[k]) is not type(y[k]):
                            raise Diff(f"{table}.{k}: {x[k]!r} ({type(x[k]).__name__}) / {y[k]!r}")
                        if isinstance(x[k], str):
                            self.text(x[k], y[k], f"{table}.{k}")
                        elif x[k] != y[k]:
                            raise Diff(f"{table}.{k}: {x[k]!r} / {y[k]!r} in {x}")
                self.stats["rows compared"] += len(p)
            for sub in ("attachments", "attachments/inbox"):
                a, b = self.stack.folder["py"] / sub, self.stack.folder["go"] / sub
                names_p = {f.name for f in a.glob("*") if f.is_file()}
                names_g = {f.name for f in b.glob("*") if f.is_file()}
                if {self.p2g.get(n, n) for n in names_p} != names_g:
                    raise Diff(f"files in {sub}: {len(names_p)} / {len(names_g)}: "
                               f"{[n for n in names_p if self.p2g.get(n, n) not in names_g]} / "
                               f"{[n for n in names_g if self.g2p.get(n, n) not in names_p]}")
                for n in names_p:
                    if (a / n).read_bytes() != (b / self.p2g.get(n, n)).read_bytes():
                        raise Diff(f"file {sub}/{n} differs")
                    self.stats["files compared"] += 1
            if con_g.execute("pragma foreign_key_check").fetchall():
                raise Diff("broken links in Go's database")
            self.stats["database compared"] += 1
        except Diff as error:
            # One change shows once, not after every later request
            key = re.sub(r"\n.*", "", str(error), flags=re.S)
            if once or not any(key in d for d in self.diffs):
                self.fail("rows after " + label, str(error))
        finally:
            con_p.close()
            con_g.close()


def copy_data(source, target):
    shutil.rmtree(target, ignore_errors=True)
    shutil.copytree(source, target)
