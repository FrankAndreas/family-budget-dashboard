"""The contract check's sessions (scripts/contract-check.sh makes the images and the network, then runs this):

  fakes   the stand-ins for the hub, the inventory and the AI service, until stopped
  run     the sessions against both backends, in their images, over HTTP:
    session de, session en   one long session on fresh data, everybody in German, then in English: every route and every
                             refusal a request can cause, each answer, every row and file compared (contract_stack.py)
    swapped                  each backend goes on with the other's data
    views                    both read the same data: every GET for every person, and the export
    crossover                one data folder, Python -> Go -> Python (and Go -> Python -> Go): bookings, a bank file, a
                             Migros file, a scanned photo and a mail at each stop; balances stay, known lines stay known
    deliberate               the spec's "Deliberate differences", each shown with a request to both
  At the end: the routes and refusal codes no request met.

All people and data are invented. Exit status 3: something differs.
"""

import argparse
import ast
import base64
import io
import json
import re
import shutil
import sqlite3
import sys
import time
import zlib
from datetime import date, datetime, timedelta, timezone
from pathlib import Path
from zoneinfo import ZoneInfo

from contract_stack import INBOUND, ROOT, UUID, Compare, Stack, certificate, copy_data, fakes

# who: (hub role, access)
PEOPLE = {
    "Anna": ("PARENT", True), "Ben": ("PARENT", True), "Lia": ("CHILD", True), "Tim": ("CHILD", True),
    "Max": ("CHILD", True), "Rudi": ("CHILD", True), "Vera": ("CHILD", False),
}
IBAN_A, IBAN_B, IBAN_L = "CH93 0076 2011 6238 5295 7", "CH56 0483 5012 3456 7800 9", "DE89 3704 0044 0532 0130 00"
BANK_HEADER = "IBAN;Booked At;Text;Credit/Debit Amount;Balance;Valuta Date"
MIGROS_HEADER = "Datum;Zeit;Filiale;Kassennummer;Transaktionsnummer;Artikel;Menge;Aktion;Umsatz"


# --- days -------------------------------------------------------------------------------------------------------------

# The session's days are written as of October 2026 and moved so that October is last month: every one of them is past,
# whatever day the check runs on (no future day is taken for an archived investment), and what was before stays before.
# This month's figures come from the bookings made without a date, which are today's (`bookings` makes several of each
# kind). The backends' clocks and this machine's must agree; the months are Zurich's, as the app's are.
TODAY = datetime.now(ZoneInfo("Europe/Zurich")).date()
MOVE = (TODAY.year - 2026) * 12 + TODAY.month - 11


def moved(year, month, day):
    """(year, month, day) MOVE months later; the last day of a month stays the last day."""
    def last(y, m):
        return (date(y + m // 12, m % 12 + 1, 1) - timedelta(days=1)).day

    y, m = divmod(year * 12 + month - 1 + MOVE, 12)
    return y, m + 1, last(y, m + 1) if day == last(year, month) else min(day, last(y, m + 1))


def D(text):
    """text with every 2026-MM[-DD] and DD.MM.2026 in it moved."""
    def iso(found):
        y, m, d = moved(2026, int(found[1]), int(found[2] or 1))
        return f"{y}-{m:02}" + (f"-{d:02}" if found[2] else "")

    def swiss(found):
        y, m, d = moved(2026, int(found[2]), int(found[1]))
        return f"{d:02}.{m:02}.{y}"

    text = re.sub(r"2026-(0[1-9]|1[0-2])(?!\d)(?:-(\d\d))?", iso, text)
    return re.sub(r"(?<!\d)(\d\d)\.(0[1-9]|1[0-2])\.2026", swiss, text)


# --- invented files ---------------------------------------------------------------------------------------------------


def picture(kind="PNG", size=(320, 200), seed=0):
    from PIL import Image

    image = Image.new("RGB", size, (200, (seed * 37) % 256, 120))
    for x in range(0, size[0], 7):
        for y in range(0, size[1], 11):
            image.putpixel((x, y), ((x + seed) % 256, y % 256, (x * y) % 256))
    out = io.BytesIO()
    image.save(out, format=kind)
    return out.getvalue()


def pdf(pages, scanned=False):
    """A small PDF: text lines per page, or (scanned) one grey picture per page."""
    objects = ["<< /Type /Catalog /Pages 2 0 R >>", ""]
    kids = []
    objects.append("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
    for lines in pages:
        if scanned:
            data = zlib.compress(bytes((x * y) % 256 for y in range(100) for x in range(100)))
            objects.append((f"<< /Type /XObject /Subtype /Image /Width 100 /Height 100 /ColorSpace /DeviceGray "
                            f"/BitsPerComponent 8 /Filter /FlateDecode /Length {len(data)} >>", data))
            image = len(objects)
            content = b"q 500 0 0 700 40 60 cm /Im0 Do Q"
            resources = f"<< /XObject << /Im0 {image} 0 R >> >>"
        else:
            body = "".join(f"BT /F1 11 Tf 50 {780 - 16 * i} Td ({line}) Tj ET\n" for i, line in enumerate(lines))
            content = body.encode("latin-1")
            resources = "<< /Font << /F1 3 0 R >> >>"
        objects.append((f"<< /Length {len(content)} >>", content))
        objects.append(f"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources {resources} "
                       f"/Contents {len(objects)} 0 R >>")
        kids.append(len(objects))
    objects[1] = f"<< /Type /Pages /Count {len(kids)} /Kids [{' '.join(f'{k} 0 R' for k in kids)}] >>"
    out = io.BytesIO()
    out.write(b"%PDF-1.4\n")
    offsets = []
    for number, obj in enumerate(objects, 1):
        offsets.append(out.tell())
        out.write(f"{number} 0 obj\n".encode())
        if isinstance(obj, tuple):
            out.write(obj[0].encode() + b"\nstream\n" + obj[1] + b"\nendstream")
        else:
            out.write(obj.encode())
        out.write(b"\nendobj\n")
    xref = out.tell()
    out.write(f"xref\n0 {len(objects) + 1}\n0000000000 65535 f \n".encode())
    for offset in offsets:
        out.write(f"{offset:010} 00000 n \n".encode())
    out.write(f"trailer\n<< /Size {len(objects) + 1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode())
    return out.getvalue()


def mail(sender, message_id, subject="WG: Ihre Bestellung", body="Total CHF 12.50\n", attached=None):
    head = (f"From: {sender}\nTo: invoice@example.ch\nSubject: {subject}\nDate: Thu, 22 Oct 2026 18:30:00 +0200\n"
            f"Message-ID: {message_id}\nMIME-Version: 1.0\n")
    text = f'Content-Type: text/plain; charset="utf-8"\nContent-Transfer-Encoding: 8bit\n\n{body}'
    if attached is None:
        return (head + text).encode()
    name, kind, data = attached
    return (head + 'Content-Type: multipart/mixed; boundary="mix"\n\n--mix\n' + text + f"\n--mix\nContent-Type: {kind}\n"
            f'Content-Transfer-Encoding: base64\nContent-Disposition: attachment; filename="{name}"\n\n'
            + base64.encodebytes(data).decode() + "--mix--\n").encode()


def bank(*lines):
    """lines: (iban, day, text, amount, balance)"""
    rows = [f"{iban.replace(' ', '')};{day} 00:00:00.0;{text};{amount};{balance};{day} 00:00:00.0"
            for iban, day, text, amount, balance in lines]
    return D("\n".join([BANK_HEADER, *rows]) + "\n").encode()


def migros(*lines):
    """lines: (dd.mm.yyyy, time, number, article, quantity, paid)"""
    rows = [f"{day};{clock};MM Beispiel;262;{number};{article};{quantity};0.00;{paid}"
            for day, clock, number, article, quantity, paid in lines]
    return D("﻿" + "\n".join([MIGROS_HEADER, *rows]) + "\n").encode()


def upload(name, data, kind="application/octet-stream"):
    return {"file": (name, data, kind)}


# --- what Python knows ------------------------------------------------------------------------------------------------


def message_patterns():
    """(key, language, the text as a pattern) of every message in messages.py."""
    tree = ast.parse((ROOT / "backend/app/messages.py").read_text())
    for node in tree.body:
        if isinstance(node, (ast.Assign, ast.AnnAssign)):
            target = node.targets[0] if isinstance(node, ast.Assign) else node.target
            if getattr(target, "id", "") == "MESSAGES":
                table = ast.literal_eval(node.value)
                break
    patterns = []
    for lang, texts in table.items():
        for key, text in texts.items():
            parts = re.split(r"(?<!\{)\{(\w+)\}(?!\})", text)
            out = "".join(re.escape(part.replace("{{", "{").replace("}}", "}")) if i % 2 == 0 else ".+?"
                          for i, part in enumerate(parts))
            patterns.append((key, lang, re.compile(out, re.S)))
    return patterns


def route_list(stack):
    """Every (method, path) Python's own API description and the root routes name."""
    spec = stack.http.get(stack.base["py"] + "/openapi.json").json()
    routes = []
    for path, methods in spec["paths"].items():
        for method in methods:
            pattern = re.compile(re.sub(r"\\\{\w+\\\}", "[^/]*", re.escape(path)))
            routes.append((method.upper(), path, pattern))
    # The fixed paths first, so /users/removed isn't taken for /users/{user_id}
    return sorted(routes, key=lambda r: (r[1].count("{"), r[1]))


# --- the session ------------------------------------------------------------------------------------------------------


class Session(Compare):
    def one(self, sql, *args):
        found = self.select(sql, *args)
        if not found:
            raise SystemExit(f"the script expected a row: {sql} {args}")
        return found[0]["id"]

    def cat(self, key):
        return self.one("select id from categories where default_key=? or system_key=?", key, key)

    def user(self, name):
        return self.one("select id from users where username=?", name)

    def account(self, name, owner):
        return self.one("select a.id from accounts a join users u on u.id=a.user_id where a.name=? and u.username=?",
                        name, owner)

    def settle(self, states=("waiting", "reading")):
        """Waits until neither backend is still reading a scanned photo. Where photos stay waiting (AI off, reads used
        up), pass ("reading",): the reader then gets two seconds to start."""
        if "waiting" not in states:
            time.sleep(2)
        for _ in range(600):
            busy = 0
            for side in ("py", "go"):
                con = self.connect(side)
                try:
                    marks = ",".join("?" * len(states))
                    busy += con.execute(f"select count(*) from inbox_photos where read_state in ({marks})",
                                        states).fetchone()[0]
                finally:
                    con.close()
            if not busy:
                return
            time.sleep(0.1)
        self.fail("settle", "a scanned photo stays unread")

    def asked(self, kind="ai", pdf=False):
        """Both backends' requests to the AI (or the inventory) since the last look, compared."""
        requests = self.stack.take(kind)
        if kind == "inv":
            half = len(requests) // 2
            if len(requests) % 2:
                self.fail("inventory requests", f"uneven: {requests}")
            for p, g in zip(requests[:half] if half == 1 else requests[::2], requests[half:] if half == 1 else requests[1::2]):
                try:
                    self.value(p, g, "inventory request")
                except Exception as error:
                    self.fail("inventory request", str(error))
            self.stats["inventory requests"] += len(requests)
            return
        sides = {"1001": [], "1002": []}
        for r in requests:
            number = "1001" if "/1001/" in r["path"] else "1002"
            body = json.loads(r["body"])
            for message in body.get("messages", []):
                parts = message.get("content")
                if isinstance(parts, list):
                    for part in parts:
                        url = (part.get("image_url") or {}).get("url", "")
                        if url.startswith("data:"):
                            part["image_url"]["url"] = url.split(",")[0]
                        elif pdf and part.get("type") == "text":
                            # A PDF's text is laid out differently (deliberate): only its words are compared
                            part["text"] = " ".join(part["text"].split())
            sides[number].append({
                "path": r["path"].replace(number, "PRODUCT"),
                "headers": {k: v for k, v in r["headers"].items() if k in ("authorization", "content-type")},
                "body": body,
            })
        try:
            self.value(sides["1001"], sides["1002"], "AI request")
        except Exception as error:
            self.fail("AI requests", str(error)[:1500])
        self.stats["AI requests compared"] += len(sides["1001"])

    # -- parts of the session

    def guards(self):
        self.step = "guards"
        for path in ("//", "//health", "/hub", "/categories", "/me"):
            self.req(None, "GET", path, headers={"Accept-Language": self.lang})
        self.req(None, "GET", "/me", headers={"Accept-Language": self.lang}, expect=401)
        self.req(None, "GET", "/me", headers={"Authorization": "Bearer nope", "Accept-Language": self.lang}, expect=401)
        self.req("Anna", "GET", "/me", headers={"Cf-Connecting-Ip": "203.0.113.7", "Accept-Language": self.lang},
                 expect=401)
        cookie = {"Cookie": "hub_session=tok-Anna", "Accept-Language": self.lang}
        self.req(None, "GET", "/me", headers=cookie, expect=200)
        self.req(None, "POST", "/tags", {"name": "Cookie"}, headers=cookie, expect=403)
        self.req(None, "POST", "/tags", {"name": "Cookie"}, headers={**cookie, "X-Requested-With": "budget"},
                 expect=200)
        self.req("Vera", "GET", "/me", headers={"Accept-Language": self.lang}, expect=403)
        for method in ("GET", "POST"):
            self.req(None, "OPTIONS", "/accounts", headers={
                "Origin": "http://localhost:3000", "Access-Control-Request-Method": method,
                "Access-Control-Request-Headers": "authorization"})
        self.req(None, "OPTIONS", "/accounts", headers={
            "Origin": "http://evil.example.test", "Access-Control-Request-Method": "GET"})
        self.req("Anna", "GET", "/me", headers={"Origin": "http://localhost:3000"})
        self.stack.ctl("down", on=1)
        self.req("Unknown", "GET", "/me", headers={"Accept-Language": self.lang}, expect=503)
        self.req("Anna", "GET", "/users", expect=503)
        self.stack.ctl("down", on=0)
        self.stack.ctl("renew", names="Ben")
        self.req("Ben", "GET", "/me", headers={"Cookie": "hub_session=tok-Ben"}, expect=200)

    def family(self):
        self.step = "family"
        for name in ("Anna", "Ben", "Lia", "Tim", "Max", "Rudi"):
            self.req(name, "GET", "/me", expect=200)
        self.req("Anna", "GET", "/users", expect=200)
        lia, mx, rudi, anna, ben, tim = (self.user(n) for n in ("Lia", "Max", "Rudi", "Anna", "Ben", "Tim"))
        for child in (lia, mx, rudi):
            self.req("Anna", "PUT", f"/users/{child}", {"has_allowance": True}, expect=200)
        self.req("Anna", "PUT", f"/users/{ben}", {"privacy_enabled": True}, expect=403)
        self.req("Anna", "PUT", f"/users/{ben}", {"has_allowance": False}, expect=400)
        self.req("Anna", "PUT", "/users/00000000-0000-4000-8000-000000000000", {"has_allowance": False}, expect=404)
        self.req("Lia", "PUT", f"/users/{tim}", {"has_allowance": True}, expect=403)
        self.req("Anna", "PATCH", "/me/privacy", {"privacy_enabled": True}, expect=403)
        self.req("Lia", "PATCH", "/me/privacy", {"privacy_enabled": True}, expect=200)
        self.req("Anna", "GET", "/users")
        self.req("Lia", "PATCH", "/me/privacy", {"privacy_enabled": False}, expect=200)
        self.req("Lia", "PATCH", "/me/privacy", {}, expect=200)
        for key in ("overview", "analytics", "common", None):
            self.req("Anna", "PUT", "/me/start-view", {"start_view": key}, expect=200)
        self.req("Lia", "PUT", "/me/start-view", {"start_view": "wishes"}, expect=200)
        self.req("Lia", "PUT", "/me/start-view", {"start_view": "bills"}, expect=403)
        self.req("Anna", "PUT", "/me/start-view", {"start_view": "nonsense"}, expect=422)
        self.req("Tim", "GET", "/accounts", expect=403)
        self.req("Tim", "PUT", "/me/start-view", {"start_view": "wishes"}, expect=403)

    def categories_and_tags(self):
        self.step = "categories"
        groceries, unsorted = self.cat("GROCERIES"), self.cat("UNSORTED")
        self.req("Anna", "GET", "/categories", expect=200)
        self.req("Lia", "GET", "/categories", expect=200)
        self.req("Anna", "GET", "/categories/usage", expect=200)
        self.req("Lia", "GET", "/categories/usage", expect=403)
        made = self.req("Anna", "POST", "/categories", {"name": " Haustier ", "type": "EXPENSE", "icon": "🐕"},
                        expect=200)["id"]
        self.req("Anna", "POST", "/categories", {"name": "haustier", "type": "EXPENSE"}, expect=400)
        self.req("Anna", "POST", "/categories", {"name": "Umbuchung", "type": "EXPENSE"}, expect=400)
        self.req("Anna", "POST", "/categories", {"name": "Neu", "type": "TRANSFER"}, expect=400)
        self.req("Lia", "POST", "/categories", {"name": "Neu", "type": "EXPENSE"}, expect=403)
        self.req("Anna", "POST", "/categories", {"name": "", "type": "EXPENSE"}, expect=422)
        self.req("Anna", "PUT", f"/categories/{made}", {"name": "Haustiere", "type": "INCOME", "icon": ""}, expect=200)
        self.req("Anna", "PUT", f"/categories/{made}", {"type": "EXPENSE"}, expect=200)
        self.req("Anna", "PUT", f"/categories/{groceries}", {"name": "Lebensmittel"}, expect=200)
        self.req("Anna", "PUT", f"/categories/{unsorted}", {"name": "Anders"}, expect=400)
        self.req("Anna", "PUT", f"/categories/{unsorted}", {"icon": "?"}, expect=200)
        self.req("Anna", "PUT", f"/categories/{made}", {"name": "Miete"}, expect=400)
        self.req("Anna", "PUT", "/categories/nope", {"name": "x"}, expect=404)
        self.req("Anna", "DELETE", f"/categories/{unsorted}", expect=400)
        gone = self.req("Anna", "POST", "/categories", {"name": "Kurz", "type": "EXPENSE"}, expect=200)["id"]
        self.req("Anna", "DELETE", f"/categories/{gone}", expect=200)
        self.req("Anna", "DELETE", f"/categories/{gone}", expect=404)

        self.step = "tags"
        velo = self.req("Anna", "POST", "/tags", {"name": "Velo", "icon": "🚲"}, expect=200)["id"]
        garden = self.req("Anna", "POST", "/tags", {"name": "Garten"}, expect=200)["id"]
        self.req("Anna", "POST", "/tags", {"name": "VELO"}, expect=400)
        self.req("Lia", "POST", "/tags", {"name": "Kind"}, expect=403)
        self.req("Anna", "PUT", f"/tags/{garden}", {"name": "velo"}, expect=400)
        self.req("Anna", "PUT", f"/tags/{garden}", {"name": "Balkon", "icon": "🌿"}, expect=200)
        self.req("Anna", "PUT", "/tags/nope", {"name": "x"}, expect=404)
        self.req("Lia", "GET", "/tags", expect=200)
        self.req("Anna", "GET", "/tags/usage", expect=200)
        short = self.req("Anna", "POST", "/tags", {"name": "Kurz"}, expect=200)["id"]
        self.req("Anna", "DELETE", f"/tags/{short}", expect=200)
        self.ids.update(velo=velo, garden=garden, pet=made)

    def accounts(self):
        self.step = "accounts"
        for who, body, expect in (
            ("Anna", {"name": "Privat", "type": "BANK", "iban": IBAN_A}, 200),
            ("Anna", {"name": "Bargeld", "type": "CASH"}, 200),
            ("Anna", {"name": "Twint", "type": "CLEARING"}, 200),
            ("Anna", {"name": "Sparen", "type": "SAVINGS"}, 200),
            ("Ben", {"name": "Privat", "type": "BANK", "iban": IBAN_B}, 200),
            ("Lia", {"name": "Jugendkonto", "type": "BANK"}, 200),
            ("Lia", {"name": "Zweit", "iban": IBAN_L}, 403),
            ("Max", {"name": "Max Konto"}, 200),
            ("Rudi", {"name": "Rudi Konto"}, 200),
            ("Anna", {"name": "Falsch", "iban": "CH00 0000"}, 400),
            ("Anna", {"name": "Doppelt", "iban": IBAN_B}, 400),
        ):
            self.req(who, "POST", "/accounts", body, expect=expect)
        tim, ben = self.user("Tim"), self.user("Ben")
        self.req("Anna", "POST", "/accounts", {"name": "Kind", "user_id": tim}, expect=403)
        self.req("Anna", "POST", "/accounts", {"name": "Fremd", "user_id": ben}, expect=403)
        self.req("Anna", "POST", "/accounts", {"name": "Niemand", "user_id": "nope"}, expect=404)
        mine, his = self.account("Privat", "Anna"), self.account("Privat", "Ben")
        for who in ("Anna", "Ben", "Lia"):
            self.req(who, "GET", "/accounts", expect=200)
        self.req("Anna", "PUT", f"/accounts/{his}", {"name": "Meins"}, expect=403)
        self.req("Anna", "PUT", "/accounts/nope", {"name": "x"}, expect=404)
        self.req("Lia", "PUT", f"/accounts/{self.account('Jugendkonto', 'Lia')}", {"iban": IBAN_L}, expect=403)
        self.req("Anna", "PUT", f"/accounts/{mine}", {"name": "Lohnkonto", "type": "BANK", "iban": IBAN_A}, expect=200)
        self.req("Anna", "PUT", f"/accounts/{mine}", {"iban": IBAN_B}, expect=400)
        spare = self.req("Anna", "POST", "/accounts", {"name": "Weg"}, expect=200)["id"]
        self.req("Anna", "DELETE", f"/accounts/{spare}", expect=200)
        self.req("Ben", "DELETE", f"/accounts/{mine}", expect=403)
        self.req("Anna", "PUT", f"/users/{self.user('Lia')}", {"has_allowance": False}, expect=400)

    def splits(self):
        self.step = "splits"
        anna, ben = self.user("Anna"), self.user("Ben")
        half = self.req("Anna", "POST", "/splits", {"name": "Halb", "shares": {anna: 50, ben: 50}}, expect=200)["id"]
        self.req("Ben", "POST", "/splits", {"name": "Drittel", "shares": {anna: 33, ben: 67}}, expect=200)
        self.req("Anna", "POST", "/splits", {"name": "Ohne", "shares": {anna: 100}}, expect=400)
        self.req("Anna", "POST", "/splits", {"name": "Zuviel", "shares": {anna: 60, ben: 60}}, expect=400)
        self.req("Anna", "POST", "/splits", {"name": "Halb", "shares": {anna: 40, ben: 60}}, expect=400)
        self.req("Lia", "GET", "/splits", expect=403)
        spare = self.req("Anna", "POST", "/splits", {"name": "Weg", "shares": {anna: 10, ben: 90}}, expect=200)["id"]
        self.req("Anna", "POST", "/splits", {"name": "Viertel", "shares": {anna: 75, ben: 25}}, expect=200)
        self.req("Anna", "POST", "/splits", {"name": "Fünf", "shares": {anna: 1, ben: 99}}, expect=400)
        self.req("Anna", "PUT", f"/splits/{spare}", {"name": "Fast weg", "shares": {anna: 20, ben: 80}}, expect=200)
        self.req("Anna", "PUT", "/splits/nope", {"name": "x", "shares": {anna: 50, ben: 50}}, expect=400)
        self.req("Anna", "DELETE", f"/splits/{spare}", expect=200)
        self.req("Anna", "GET", "/splits", expect=200)
        self.ids["half"] = half

    def bookings(self):
        self.step = "bookings"
        mine, cash = self.account("Lohnkonto", "Anna"), self.account("Bargeld", "Anna")
        his, lias = self.account("Privat", "Ben"), self.account("Jugendkonto", "Lia")
        groceries, salary, dining = self.cat("GROCERIES"), self.cat("SALARY"), self.cat("DINING_OUT")
        settle, transfer = self.cat("SETTLE_UP"), self.cat("TRANSFER")
        tim, ben = self.user("Tim"), self.user("Ben")
        half = self.ids["half"]

        def book(who, body, expect=200, account=mine):
            body = {"account_id": account, **body}
            return self.req(who, "POST", "/transactions", body, expect=expect)

        book("Anna", {"amount": 6500, "category_id": salary, "description": "Lohn", "date": D("2026-09-25T10:00:00Z")})
        first = book("Anna", {"amount": 84.35, "category_id": groceries, "description": "Migros",
                              "date": D("2026-10-03")}, 200)["id"]
        for amount in (33.333, 0.005, 2.675, 1.005, 1234567.89, -12):
            book("Anna", {"amount": amount, "category_id": dining, "date": D("2026-10-05T22:30:00+02:00")})
        book("Anna", {"amount": 0, "category_id": dining}, 422)
        book("Anna", {"amount": 1.5, "category_id": dining, "date": None, "member_id": None, "split_id": None,
                      "asset_id": None, "description": None, "reference": None, "items": None})
        book("Anna", {"category_id": dining}, 422)
        book("Anna", {"amount": 9.9, "category_id": "nope"}, 400)
        book("Anna", {"amount": 9.9, "category_id": settle}, 400)
        book("Anna", {"amount": 25, "category_id": groceries, "member_id": tim, "date": D("2026-10-08")})
        book("Anna", {"amount": 25, "category_id": groceries, "member_id": ben}, 400)
        book("Lia", {"amount": 25, "category_id": groceries, "member_id": tim}, 400, lias)
        shared = book("Anna", {"amount": 101.05, "category_id": groceries, "split_id": half,
                               "description": "Gemeinsam", "date": D("2026-10-09")})["id"]
        book("Ben", {"amount": 40, "category_id": dining, "split_id": half, "date": D("2026-10-10")}, 200, his)
        book("Anna", {"amount": 5, "category_id": salary, "split_id": half}, 400)
        book("Lia", {"amount": 5, "category_id": groceries, "split_id": half}, 400, lias)
        book("Anna", {"amount": 5, "category_id": groceries, "split_id": "nope"}, 400)
        book("Anna", {"amount": 5, "category_id": groceries, "asset_id": "nope"}, 400)
        book("Anna", {"amount": 5, "category_id": groceries, "asset_purchase": True}, 400)
        book("Anna", {"amount": 5, "category_id": groceries}, 403, his)
        book("Anna", {"amount": 5, "category_id": groceries}, 404, "nope")
        book("Lia", {"amount": 12.5, "category_id": dining, "description": "Kino"}, 200, lias)
        refund = book("Anna", {"amount": 7.3, "category_id": groceries, "refund": True, "date": D("2026-10-11")})["id"]
        book("Anna", {"amount": 50, "category_id": transfer}, 400)
        # Today's, so this month's reports, budgets and "my costs" have something of each kind on every day
        book("Anna", {"amount": 6400, "category_id": salary, "description": "Lohn heute"})
        book("Anna", {"amount": 18.4, "category_id": groceries, "member_id": tim})
        book("Anna", {"amount": 61.2, "category_id": groceries, "split_id": half})
        book("Ben", {"amount": 23.7, "category_id": dining, "split_id": half}, 200, his)
        book("Anna", {"amount": 3.15, "category_id": groceries, "refund": True})
        book("Anna", {"items": [{"name": "Glocke", "amount": 12.9, "category_id": dining, "tag_ids": [self.ids["velo"]],
                                 "person_id": tim}, {"name": "Brot", "amount": 4.1, "category_id": groceries}]})

        items = [
            {"name": "Velohelm", "amount": 79.9, "category_id": dining, "tag_ids": [self.ids["velo"]],
             "person_id": tim},
            {"name": "Brot", "amount": 3.8, "category_id": groceries},
            {"name": "Bon", "amount": -5, "category_id": groceries},
        ]
        receipt = book("Anna", {"items": items, "description": "Sportladen", "date": D("2026-10-12")})["id"]
        book("Anna", {"items": [{"name": "x", "amount": 1, "category_id": salary}]}, 400)
        book("Anna", {"items": [{"name": "x", "amount": 1, "category_id": dining, "tag_ids": ["nope"]}]}, 400)
        book("Anna", {"items": [{"name": "x", "amount": 1, "category_id": dining, "person_id": "nope"}]}, 400)
        book("Anna", {"items": [{"name": "x", "amount": -1, "category_id": dining}]}, 400)

        self.step = "bookings changed"
        put = lambda who, what, body, expect=200: self.req(who, "PUT", f"/transactions/{what}", body, expect=expect)
        put("Anna", first, {"amount": 85, "description": "Migros Bahnhof", "date": D("2026-10-04")})
        put("Anna", first, {"split_id": half})
        put("Anna", first, {"split_id": None, "member_id": tim})
        put("Anna", first, {"member_id": None, "category_id": dining})
        put("Anna", first, {"receipt_expected": True})
        put("Anna", first, {"difference_accepted": True, "description": "x"})
        put("Anna", first, {"category_id": "nope"}, 400)
        put("Anna", first, {"category_id": transfer}, 400)
        put("Anna", shared, {"category_id": salary}, 400)
        put("Anna", refund, {"amount": 8})
        put("Anna", refund, {"refund": False})
        put("Anna", receipt, {"amount": 1}, 400)
        put("Anna", receipt, {"description": "Sport AG", "date": D("2026-10-13")})
        put("Anna", receipt, {"items": items[:2]})
        put("Anna", receipt, {"items": []}, 400)
        put("Anna", receipt, {"items": [], "amount": 12, "category_id": dining})
        put("Anna", "nope", {"amount": 1}, 404)
        put("Anna", "nope", {"receipt_expected": True}, 404)
        put("Ben", first, {"amount": 1}, 403)
        for who, what, expect in (("Anna", first, 200), ("Ben", first, 404), ("Anna", "nope", 404)):
            self.req(who, "GET", f"/transactions/{what}", expect=expect)
        self.req("Anna", "GET", f"/accounts/{mine}/transactions", expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/transactions", query={"skip": 2, "limit": 3}, expect=200)
        self.req("Ben", "GET", f"/accounts/{mine}/transactions", expect=403)
        gone = book("Anna", {"amount": 1, "category_id": dining}, 200, cash)["id"]
        self.req("Ben", "DELETE", f"/transactions/{gone}", expect=403)
        self.req("Anna", "DELETE", f"/transactions/{gone}", expect=200)
        self.req("Anna", "DELETE", f"/transactions/{gone}", expect=404)
        self.req("Anna", "DELETE", f"/categories/{dining}", expect=409)
        self.req("Anna", "PUT", f"/categories/{dining}", {"type": "INCOME"}, expect=400)
        self.req("Anna", "GET", "/categories/usage", expect=200)
        self.ids.update(first=first, shared=shared, receipt=receipt)

    def files(self):
        self.step = "attachments"
        mine = self.account("Lohnkonto", "Anna")
        dining, first = self.cat("DINING_OUT"), self.ids["first"]
        png, jpg = picture(), picture("JPEG", seed=1)
        made = self.req("Anna", "POST", f"/transactions/{first}/attachments", files=upload("Quittung ä \"1\".png", png),
                        expect=200)["id"]
        eml = mail("shop@example.ch", "<x1@example.ch>")
        kept = self.req("Anna", "POST", f"/transactions/{first}/attachments", files=upload("m.eml", eml),
                        expect=200)["id"]
        self.req("Anna", "POST", f"/transactions/{first}/attachments", files=upload("b.pdf", pdf([["CHF 3.50"]])),
                 expect=200)
        self.req("Anna", "POST", "/transactions/nope/attachments", files=upload("a.png", png), expect=404)
        self.req("Ben", "POST", f"/transactions/{first}/attachments", files=upload("a.png", png), expect=404)
        self.req("Anna", "POST", "/attachments", files=upload("a.txt", b"just text"), expect=400)
        self.req("Anna", "POST", "/attachments", files=upload("a.png", png + b"\0" * (10 * 1024 * 1024)), expect=400)
        self.req("Anna", "POST", "/attachments", files={"other": ("a", b"x")}, expect=422)
        pending = self.req("Anna", "POST", "/attachments", files=upload("../../k.jpg", jpg), expect=200)["id"]
        self.req("Ben", "POST", "/transactions", {"account_id": self.account("Privat", "Ben"), "amount": 2,
                                                  "category_id": dining, "attachment_ids": [pending]}, expect=400)
        with_file = self.req("Anna", "POST", "/transactions", {
            "account_id": mine, "amount": 2, "category_id": dining, "attachment_ids": [pending]}, expect=200)["id"]
        self.req("Anna", "PUT", f"/transactions/{with_file}", {"attachment_ids": [pending]}, expect=400)
        later = self.req("Anna", "POST", "/attachments", files=upload("c.png", picture(seed=2)), expect=200)["id"]
        self.req("Anna", "PUT", f"/transactions/{with_file}", {"attachment_ids": [later]}, expect=200)
        for attachment in (made, kept, later):
            self.req("Anna", "GET", f"/attachments/{attachment}", expect=200)
        self.req("Anna", "GET", f"/attachments/{made}", headers={"Range": "bytes=0-9"}, expect=206)
        self.req("Ben", "GET", f"/attachments/{made}", expect=404)
        self.req("Anna", "GET", "/attachments/nope", expect=404)
        self.req("Ben", "DELETE", f"/attachments/{made}", expect=404)
        self.req("Anna", "DELETE", f"/attachments/{made}", expect=200)
        self.req("Anna", "DELETE", f"/attachments/{made}", expect=404)

    def investments(self):
        self.step = "assets"
        anna, ben, half = self.user("Anna"), self.user("Ben"), self.ids["half"]
        velo, dining = self.ids["velo"], self.cat("DINING_OUT")
        mine = self.account("Lohnkonto", "Anna")

        def body(**over):
            return {"name": "Velo", "price": 1999.95, "purchase_date": "2024-02-29", "lifespan_years": 7,
                    "owner_id": anna, "tag_ids": [velo], **over}

        own = self.req("Anna", "POST", "/assets", body(), expect=200)["id"]
        common = self.req("Anna", "POST", "/assets", body(name="Sofa", owner_id=None, split_id=half, price=3200,
                                                           tag_ids=[]), expect=200)["id"]
        lease = self.req("Ben", "POST", "/assets", body(name="Auto", owner_id=None, split_id=half, price=5000,
                                                         kind="LEASE", lease_rate=299.95, lease_months=48,
                                                         lease_final=8000, lifespan_years=10), expect=200)["id"]
        self.req("Anna", "POST", "/assets", body(kind="LEASE"), expect=400)
        self.req("Anna", "POST", "/assets", body(split_id=half), expect=400)
        self.req("Anna", "POST", "/assets", body(owner_id=ben), expect=403)
        self.req("Anna", "POST", "/assets", body(tag_ids=["nope"]), expect=400)
        self.req("Anna", "POST", "/assets", body(owner_id=None, split_id="nope"), expect=400)
        self.req("Lia", "GET", "/assets", expect=403)
        self.req("Anna", "PUT", f"/assets/{own}", body(name="E-Velo", price=3500.5, notes="blau"), expect=200)
        self.req("Anna", "PUT", "/assets/nope", body(), expect=404)
        self.req("Anna", "GET", "/assets", expect=200)
        self.req("Ben", "GET", f"/assets/{own}", expect=404)
        repair = self.req("Anna", "POST", "/transactions", {
            "account_id": mine, "amount": 80, "category_id": dining, "asset_id": own, "date": D("2026-10-02")},
            expect=200)["id"]
        bought = self.req("Anna", "POST", "/transactions", {
            "account_id": mine, "amount": 3499, "category_id": dining, "asset_id": own, "asset_purchase": True,
            "date": D("2026-09-30")}, expect=200)["id"]
        self.req("Anna", "PUT", f"/transactions/{repair}", {"asset_purchase": True}, expect=200)
        self.req("Anna", "PUT", f"/transactions/{bought}", {"asset_purchase": True}, expect=200)
        refund = self.req("Anna", "POST", "/transactions", {
            "account_id": mine, "amount": 4, "category_id": dining, "asset_id": own, "refund": True}, expect=200)["id"]
        self.req("Anna", "PUT", f"/transactions/{refund}", {"asset_purchase": True}, expect=400)
        self.req("Anna", "GET", f"/assets/{own}", expect=200)
        self.req("Anna", "POST", f"/assets/{own}/archive", {"archived_on": "2023-01-01"}, expect=400)
        self.req("Anna", "POST", f"/assets/{own}/archive", {"archived_on": D("2026-10-20")}, expect=200)
        self.req("Anna", "POST", "/transactions", {"account_id": mine, "amount": 1, "category_id": dining,
                                                   "asset_id": own}, expect=400)
        self.req("Anna", "DELETE", f"/assets/{own}/archive", expect=200)
        gone = self.req("Anna", "POST", "/assets", body(name="Zelt"), expect=200)["id"]
        self.req("Anna", "DELETE", f"/assets/{gone}", expect=200)
        self.req("Anna", "DELETE", f"/assets/{gone}", expect=404)
        self.ids.update(own_asset=own, common_asset=common, lease=lease, bought=bought)

        self.step = "planned costs"
        utilities = self.cat("UTILITIES")

        def cost(**over):
            return {"name": "Serafe", "category_id": utilities, "amount": 335, "frequency": "YEARLY", "due_month": 3,
                    "owner_id": anna, **over}

        yearly = self.req("Anna", "POST", "/planned-costs", cost(), expect=200)["id"]
        self.req("Anna", "POST", "/planned-costs", cost(name="Strom", amount=120.05, frequency="MONTHLY",
                                                        due_month=None, owner_id=None, split_id=half), expect=200)
        self.req("Anna", "POST", "/planned-costs", cost(due_month=None), expect=400)
        self.req("Anna", "POST", "/planned-costs", cost(frequency="MONTHLY"), expect=400)
        self.req("Anna", "POST", "/planned-costs", cost(category_id="nope"), expect=400)
        self.req("Anna", "POST", "/planned-costs", cost(category_id=self.cat("SALARY")))
        self.req("Anna", "PUT", f"/planned-costs/{yearly}", cost(amount=340.4, due_month=12, notes="x"), expect=200)
        self.req("Anna", "PUT", "/planned-costs/nope", cost(), expect=404)
        for query in ({}, {"frequency": "YEARLY"}, {"frequency": "MONTHLY"}, {"frequency": "X"}):
            self.req("Anna", "GET", "/planned-costs", query=query, expect=200)
        self.req("Anna", "DELETE", "/planned-costs/nope", expect=404)
        spare = self.req("Anna", "POST", "/planned-costs", cost(name="Weg"), expect=200)["id"]
        self.req("Anna", "DELETE", f"/planned-costs/{spare}", expect=200)
        self.req("Anna", "DELETE", f"/splits/{half}", expect=409)
        self.req("Anna", "GET", "/common/overview", expect=200)
        self.req("Lia", "GET", "/common/overview", expect=403)

    def budgets(self):
        self.step = "budgets"
        groceries, lia, ben, tim = self.cat("GROCERIES"), self.user("Lia"), self.user("Ben"), self.user("Tim")
        made = self.req("Anna", "POST", "/budgets", {"category_id": groceries, "limit": 600}, expect=200)["id"]
        self.req("Anna", "POST", "/budgets", {"tag_id": self.ids["velo"], "limit": 99.95, "period": "YEARLY"},
                 expect=200)
        self.req("Lia", "POST", "/budgets", {"category_id": groceries, "limit": 30}, expect=200)
        self.req("Anna", "POST", "/budgets", {"category_id": "nope", "limit": 1}, expect=400)
        self.req("Anna", "POST", "/budgets", {"tag_id": "nope", "limit": 1}, expect=400)
        self.req("Anna", "POST", "/budgets", {"category_id": groceries, "limit": 1, "user_id": tim}, expect=403)
        self.req("Anna", "POST", "/budgets", {"category_id": groceries, "limit": 1, "user_id": ben}, expect=403)
        self.req("Anna", "POST", "/budgets", {"category_id": groceries, "limit": 1, "user_id": lia})
        self.req("Anna", "DELETE", f"/tags/{self.ids['velo']}", expect=409)
        self.req("Anna", "PUT", f"/budgets/{made}", {"limit": 650.5, "period": "YEARLY"}, expect=200)
        self.req("Ben", "PUT", f"/budgets/{made}", {"limit": 1}, expect=404)
        self.req("Anna", "DELETE", "/budgets/nope", expect=404)
        for query in ({}, {"user_id": lia}):
            self.req("Anna", "GET", "/budgets", query=query, expect=200)
        self.req("Anna", "GET", "/budgets", query={"user_id": ben}, expect=403)
        spare = self.req("Anna", "POST", "/budgets", {"category_id": groceries, "limit": 5}, expect=200)["id"]
        self.req("Anna", "DELETE", f"/budgets/{spare}", expect=200)

    def sharing(self):
        self.step = "shares"
        anna, ben, lia = self.user("Anna"), self.user("Ben"), self.user("Lia")
        self.req("Ben", "PUT", f"/shares/{anna}", {"level": "VIEW"}, expect=200)
        self.req("Anna", "PUT", f"/shares/{lia}", {"level": "VIEW"}, expect=400)
        self.req("Anna", "PUT", f"/shares/{anna}", {"level": "VIEW"}, expect=400)
        self.req("Lia", "PUT", f"/shares/{ben}", {"level": "NONE"}, expect=200)
        self.req("Ben", "GET", "/accounts", expect=200)
        self.req("Anna", "GET", "/shares", expect=200)
        his = self.account("Privat", "Ben")
        self.req("Anna", "GET", f"/accounts/{his}/transactions", expect=200)
        self.req("Anna", "POST", "/transactions", {"account_id": his, "amount": 3, "category_id":
                                                   self.cat("DINING_OUT")}, expect=403)
        self.req("Ben", "PUT", f"/shares/{anna}", {"level": "EDIT"}, expect=200)
        self.req("Lia", "PUT", f"/shares/{ben}", {"level": "EDIT"}, expect=200)
        self.req("Anna", "POST", "/accounts", {"name": "Für Ben", "user_id": ben}, expect=200)
        self.req("Anna", "GET", f"/users/{ben}/items", expect=200)
        self.req("Anna", "GET", "/users/nope/items", expect=404)
        self.req("Anna", "PUT", f"/shares/{ben}", {"level": "NONE"}, expect=200)
        self.req("Ben", "GET", f"/users/{anna}/items", expect=403)

    def common(self):
        self.step = "settle up"
        anna, ben, lia = self.user("Anna"), self.user("Ben"), self.user("Lia")
        mine, his = self.account("Lohnkonto", "Anna"), self.account("Privat", "Ben")
        self.req("Anna", "GET", "/common/balance", expect=200)
        self.req("Lia", "GET", "/common/balance", expect=403)
        self.req("Anna", "GET", "/common/expenses", expect=200)
        self.req("Anna", "GET", "/common/expenses", query={"limit": 1}, expect=200)
        body = {"from_user_id": ben, "to_user_id": anna, "amount": 10.35, "from_account_id": his,
                "to_account_id": mine}
        self.req("Anna", "POST", "/settlements", {**body, "to_user_id": ben}, expect=400)
        self.req("Anna", "POST", "/settlements", {**body, "to_user_id": lia}, expect=400)
        self.req("Anna", "POST", "/settlements", {**body, "to_account_id": his}, expect=400)
        made = self.req("Anna", "POST", "/settlements", {**body, "date": D("2026-10-15T12:00:00Z")}, expect=200)["id"]
        other = self.req("Ben", "POST", "/settlements", {**body, "amount": 1.005, "date": None}, expect=200)["id"]
        paid = self.select("select from_transaction_id as id from settlements where id=?", made)[0]["id"]
        self.req("Anna", "PUT", f"/transactions/{paid}", {"description": "x"}, expect=400)
        self.req("Anna", "DELETE", f"/transactions/{paid}", expect=400)
        self.req("Anna", "GET", "/settlements", expect=200)
        self.req("Anna", "GET", "/common/balance", expect=200)
        self.req("Anna", "DELETE", f"/settlements/{other}", expect=200)
        self.req("Anna", "DELETE", f"/settlements/{other}", expect=404)

    def wishes(self):
        self.step = "wishes"
        anna, ben, lia, half = self.user("Anna"), self.user("Ben"), self.user("Lia"), self.ids["half"]

        def wish(who, expect=200, **over):
            body = {"name": "Zelt", "estimate": 450, "owner_id": anna, **over}
            return self.req(who, "POST", "/wishes", body, expect=expect)

        one = wish("Anna", best_price=399.9, best_shop="Laden", best_url="https://example.test/x",
                   best_checked=D("2026-10-01"))["id"]
        two = wish("Anna", name="Kamera", estimate=None)["id"]
        three = wish("Anna", name="Ofen", owner_id=None, split_id=half)["id"]
        lias = wish("Lia", name="Ski", owner_id=lia)["id"]
        wish("Anna", 400, split_id=half)
        wish("Lia", 403, owner_id=None, split_id=half)
        wish("Ben", 403)
        wish("Anna", 422, best_url="ftp://example.test")
        self.req("Ben", "PUT", f"/wishes/{one}", {"name": "x", "owner_id": anna}, expect=404)
        self.req("Anna", "PUT", "/wishes/nope", {"name": "x", "owner_id": anna}, expect=404)
        self.req("Anna", "PUT", f"/wishes/{lias}", {"name": "x", "owner_id": lia}, expect=403)
        self.req("Anna", "PUT", f"/wishes/{two}", {"name": "Kamera 2", "owner_id": anna, "estimate": 12.345},
                 expect=200)
        move = lambda who, what, list_, direction, expect=200: self.req(
            who, "POST", f"/wishes/{what}/move", {"list": list_, "direction": direction}, expect=expect)
        move("Anna", two, "own", "up")
        move("Anna", two, "own", "up")
        move("Anna", one, "family", "up", 400)
        move("Lia", lias, "family", "up", 403)
        self.req("Anna", "POST", f"/wishes/{one}/family-plan", expect=200)
        self.req("Anna", "POST", f"/wishes/{lias}/family-plan", expect=403)
        self.req("Lia", "POST", f"/wishes/{lias}/family-plan", expect=403)
        move("Anna", one, "family", "up")
        self.req("Anna", "DELETE", f"/wishes/{three}/family-plan", expect=400)
        self.req("Anna", "GET", "/wishes/family-plan", expect=200)
        self.req("Lia", "GET", "/wishes/family-plan", expect=403)
        self.req("Anna", "DELETE", f"/wishes/{one}/family-plan", expect=200)
        self.req("Anna", "POST", f"/wishes/{two}/bought", {}, expect=200)
        move("Anna", two, "own", "down", 400)
        self.req("Anna", "DELETE", f"/wishes/{two}/bought", expect=200)
        self.req("Anna", "POST", f"/wishes/{two}/bought", {"bought_on": D("2026-01-02")}, expect=200)
        for who in ("Anna", "Ben", "Lia"):
            self.req(who, "GET", "/wishes", expect=200)
        spare = wish("Anna", name="Weg")["id"]
        self.req("Anna", "DELETE", f"/wishes/{spare}", expect=200)

    def child_and_reports(self):
        self.step = "my costs"
        self.req("Tim", "GET", "/my-costs", expect=200)
        self.req("Tim", "GET", "/my-costs", query={"month": D("2026-10")}, expect=200)
        self.req("Tim", "GET", "/my-costs", query={"month": "2026-13"}, expect=422)
        self.req("Anna", "GET", "/my-costs", expect=403)
        self.req("Lia", "GET", "/my-costs", expect=403)
        self.step = "reports"
        lia, ben = self.user("Lia"), self.user("Ben")
        for period in ("month", "3months", "year", "all"):
            self.req("Anna", "GET", "/reports/summary", query={"range": period}, expect=200)
        self.req("Anna", "GET", "/reports/summary", expect=200)
        self.req("Anna", "GET", "/reports/summary", query={"user_id": lia, "range": "all"}, expect=200)
        self.req("Ben", "GET", "/reports/summary", query={"user_id": "nope"}, expect=404)
        self.req("Lia", "GET", "/reports/summary", query={"user_id": ben}, expect=403)
        self.req("Anna", "GET", "/reports/summary", query={"range": "week"}, expect=422)

    def month_check(self):
        self.step = "month check"
        twint, mine = self.account("Twint", "Anna"), self.account("Lohnkonto", "Anna")
        dining, salary = self.cat("DINING_OUT"), self.cat("SALARY")

        def book(amount, category, day):
            self.req("Anna", "POST", "/transactions", {"account_id": twint, "amount": amount, "category_id": category,
                                                       "date": day}, expect=200)

        book(100, salary, D("2026-05-04"))
        book(60.35, dining, D("2026-05-31T23:30:00+02:00"))
        book(20, dining, D("2026-06-30T23:30:00Z"))
        book(5, salary, D("2026-04-04"))
        book(5, dining, D("2026-04-05"))
        this = datetime.now(ZoneInfo("Europe/Zurich")).strftime("%Y-%m")
        self.req("Anna", "GET", f"/accounts/{twint}/month-check", expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/month-check", expect=400)
        check = lambda month, expect: self.req("Anna", "POST", f"/accounts/{twint}/month-check/{month}", expect=expect)
        check("2026-5", 400)
        check(this, 400)
        check(D("2026-04"), 400)
        check("2025-01", 400)
        check(D("2026-05"), 200)
        check(D("2026-07"), 200)
        book(1, dining, D("2026-05-20"))
        check(D("2026-05"), 409)

    # -- imports

    def import_(self, who, path, data, name="import.csv", expect=200, **form):
        return self.req(who, "POST", path, files=upload(name, data), data=form or None, expect=expect)

    def imports(self):
        self.step = "import file"
        for who in ("Anna", "Lia", "Max"):
            self.req(who, "GET", "/import/schema", expect=200)
        self.req("Anna", "GET", "/import/template.csv", expect=200)
        self.req("Anna", "POST", "/accounts", {"name": "Doppel", "type": "CASH"}, expect=200)
        self.req("Ben", "POST", "/accounts", {"name": "Doppel", "type": "CASH"}, expect=200)
        header = "date,account,owner,category,amount,direction,description,for,shared,item,reference\n"
        long = "x" * 201
        bad = header + "".join(line + "\n" for line in (
            ",Twint,,Groceries,1,,,,,,", "1.2.2026,Twint,,Groceries,1,,,,,,", "2026-10-01,Twint,,Groceries,,,,,,,",
            "2026-10-01,Twint,,Groceries,abc,,,,,,", "2026-10-01,Twint,,Groceries,-3,,,,,,",
            "2026-10-01,,,Groceries,1,,,,,,", "2026-10-01,Nirgends,,Groceries,1,,,,,,",
            "2026-10-01,Nirgends,Ben,Groceries,1,,,,,,", "2026-10-01,Twint,,,1,,,,,,",
            "2026-10-01,Twint,,Unbekannt,1,,,,,,", "2026-10-01,Twint,,Settle up,1,,,,,,",
            "2026-10-01,Twint,,Transfer,1,,,,,,", "2026-10-01,Twint,,Transfer,1,sideways,,,,,",
            "2026-10-01,Twint,,Salary,1,in,,,,,", "2026-10-01,Twint,,Transfer,1,out,,Tim,,,",
            "2026-10-01,Twint,,Groceries,1,,,Niemand,,,", "2026-10-01,Twint,,Groceries,1,,,,Keiner,,",
            "2026-10-01,Twint,,Groceries,1,,,,,Nichts,", f"2026-10-01,Twint,,Groceries,1,,{long},,,,",
            f"2026-10-01,Twint,,Groceries,1,,,,,,{long}", "2026-10-01,Doppel,,Groceries,1,,,,,,",
        ))
        bad = D(bad)
        self.import_("Anna", "/import/preview", bad.encode())
        self.import_("Anna", "/import", bad.encode(), expect=400)
        # Ben shares view only with nobody yet: several accounts of one name, and a view-only one
        self.req("Ben", "PUT", f"/shares/{self.user('Anna')}", {"level": "VIEW"}, expect=200)
        view = header + "2026-10-01,Privat,Ben,Groceries,1,,,,,,\n2026-10-01,Doppel,,Groceries,1,,,,,,\n"
        view = D(view)
        self.import_("Anna", "/import/preview", view.encode())
        self.req("Ben", "PUT", f"/shares/{self.user('Anna')}", {"level": "EDIT"}, expect=200)
        self.import_("Anna", "/import/preview", view.encode())
        good = header + (
            "2026-10-01,Twint,,Groceries,12.30,,Coop,Tim,,,r-1\n2026-10-02,Twint,,Lebensmittel,45.05,,Migros,,Halb,,r-2\n"
            "2026-10-02,Twint,,Groceries,3,in,Retour,,,,r-3\n2026-10-03,Twint,,Transfer,100,in,Bezug,,,,r-4\n"
            "2026-10-04,Twint,,Dining Out,8.8,,Rep,,,E-Velo,r-5\n2026-10-04,Twint,,Dining Out,8.8,,Nochmal,,,,r-5\n"
            "2026-10-04T23:30:00+02:00,Twint,,Salary,8,,,,,,\n")
        good = D(good)
        self.import_("Anna", "/import/preview", good.encode(), expect=200)
        self.import_("Anna", "/import", good.encode(), expect=200)
        self.import_("Anna", "/import/preview", good.encode())
        self.import_("Anna", "/import", good.encode())
        self.import_("Anna", "/import", good.encode(), include_duplicates="3,4")
        rows = {"transactions": [{"date": D("2026-10-20"), "account": "Twint", "category": "Gift", "amount": 20.5}]}
        self.import_("Anna", "/import/preview", json.dumps(rows).encode(), "a.json")
        self.import_("Anna", "/import", json.dumps(rows["transactions"]).encode(), "a.json")
        for data, name in ((b"", "a.csv"), (b"x" * (1024 * 1024 + 1), "a.csv"), (b"\xff\xfe\x00a", "a.csv"),
                           (b'{"transactions": [}', "a.json"), (b'{"rows": []}', "a.json"),
                           (D(header + "2026-10-01,Twint,,Groceries,1,,,,,,\n" * 1001).encode(), "a.csv")):
            self.import_("Anna", "/import/preview", data, name, 400)
        self.import_("Anna", "/import/preview", good.encode(), expect=400, changes="{x")
        self.import_("Anna", "/import/preview", good.encode(), expect=400, matches="[1]")
        self.import_("Anna", "/import/preview", good.encode(), expect=400,
                     changes=json.dumps({"99": {"category": "Gift"}}))
        self.import_("Lia", "/import/preview", good.encode(), expect=403,
                     changes=json.dumps({"2": {"category": "Gift", "remember": "Coop"}}))
        self.import_("Anna", "/import/preview", good.encode(), expect=200, changes=json.dumps(
            {"2": {"category": "Salary"}, "3": {"category": "Gift", "remember": " "}}))
        moved = self.select("select id from transactions where reference='r-4'")[0]["id"]
        self.req("Anna", "PUT", f"/transactions/{moved}", {"amount": 1}, expect=400)
        for owner in ("Ben", "Rudi"):
            self.req(owner, "POST", "/accounts", {"name": "Zwei", "type": "CASH"}, expect=200)
        self.req("Rudi", "PUT", f"/shares/{self.user('Anna')}", {"level": "EDIT"}, expect=200)
        self.import_("Anna", "/import/preview", D(header + "2026-10-01,Zwei,,Groceries,1,,,,,,\n").encode())

        self.step = "import rules"
        dining, groceries = self.cat("DINING_OUT"), self.cat("GROCERIES")
        made = self.req("Anna", "POST", "/import/rules", {"text": "Bäckerei", "category_id": dining,
                                                          "receipt_expected": True}, expect=200)["id"]
        self.req("Anna", "POST", "/import/rules", {"text": "bäckerei", "category_id": dining}, expect=400)
        self.req("Anna", "POST", "/import/rules", {"text": "x", "category_id": dining}, expect=400)
        self.req("Anna", "POST", "/import/rules", {"text": "Neu", "category_id": "nope"}, expect=404)
        self.req("Anna", "POST", "/import/rules", {"text": "Neu", "category_id": self.cat("SETTLE_UP")}, expect=400)
        self.req("Lia", "GET", "/import/rules", expect=403)
        self.req("Anna", "PUT", f"/import/rules/{made}", {"text": "Bäckerei Muster", "category_id": groceries},
                 expect=200)
        self.req("Anna", "PUT", "/import/rules/nope", {"text": "Neu"}, expect=404)
        spare = self.req("Anna", "POST", "/import/rules", {"text": "Weg", "category_id": dining}, expect=200)["id"]
        self.req("Anna", "DELETE", f"/import/rules/{spare}", expect=200)
        self.req("Anna", "DELETE", f"/import/rules/{spare}", expect=404)
        self.req("Anna", "POST", "/import/rules/presets", expect=200)
        self.req("Lia", "POST", "/import/rules/presets", expect=403)
        self.req("Anna", "GET", "/import/rules", expect=200)

    def bank_import(self):
        self.step = "bank import"
        mine, his = self.account("Lohnkonto", "Anna"), self.account("Privat", "Ben")
        groceries, salary, dining = self.cat("GROCERIES"), self.cat("SALARY"), self.cat("DINING_OUT")
        # A receipt typed in before the statement: the line confirms it
        typed = self.req("Anna", "POST", "/transactions", {
            "account_id": mine, "amount": 54.5, "category_id": groceries, "date": D("2026-10-05"), "description": "Coop"},
            expect=200)["id"]
        card = "Einkauf Bäckerei Muster 06.10.2026, 08:45, Debit Mastercard-Nr. 123456xxxxxx1234"
        lines = [
            (IBAN_A, "2026-10-06", card, "-12.40", "5000.00"),
            (IBAN_A, "2026-10-07", "Coop Pronto", "-54.00", "4946.00"),
            (IBAN_A, "2026-10-08", "Gutschrift Arbeitgeber CH56 0483 5012 3456 7800 9", "6500.00", "11446.00"),
            (IBAN_A, "2026-10-09", "Kontoabschluss", "0.00", "11446.00"),
            (IBAN_A, "2026-10-10", "MM Beispiel", "-24.30", "11421.70"),
            (IBAN_A, "2026-10-11", "Onlineshop Muster", "-99.00", "11322.70"),
            (IBAN_B, "2026-10-12", "Restaurant", "-45.00", "300.00"),
        ]
        statement = bank(*lines)
        self.stack.ai(answer=json.dumps({"suggestions": [{"index": 0, "category": "Dining Out"},
                                                         {"index": 1, "category": "Groceries"}]}))
        self.import_("Anna", "/import/preview", statement, "konto.csv", ai="1")
        self.asked()
        self.stack.ai(status=500)
        self.import_("Anna", "/import/preview", statement, "konto.csv", ai="1")
        self.asked()
        many = bank(*[(IBAN_A, "2026-08-01", f"Text {i}", "-1.00", f"{i}.00") for i in range(201)])
        self.stack.ai(answer="{}")
        self.import_("Anna", "/import/preview", many, "viel.csv", ai="1")
        self.asked()
        self.import_("Anna", "/import/preview", statement, "konto.csv",
                     matches=json.dumps({"3": "nope"}))
        self.import_("Lia", "/import/preview", statement, "konto.csv", expect=403)
        unknown = bank((IBAN_L, "2026-10-06", "x", "-1.00", "1.00"))
        self.import_("Anna", "/import/preview", unknown, "k.csv")
        self.import_("Anna", "/import", statement, "konto.csv",
                     changes=json.dumps({"5": {"category": "Salary", "remember": "Gutschrift"}}))
        self.import_("Anna", "/import", statement, "konto.csv")
        self.import_("Anna", "/import/preview", statement, "konto.csv")
        latin = bank((IBAN_A, "2026-10-13", "Zürich Müller", "-5.00", "1.00")).decode().encode("cp1252")
        self.import_("Anna", "/import", latin, "l.csv")
        self.ids["statement"] = statement

        self.step = "reconcile"
        self.req("Anna", "GET", "/accounts", expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/transactions", expect=200)
        for query in ({}, {"unlinked": "true"}):
            self.req("Anna", "GET", f"/accounts/{mine}/bank-rows", query=query, expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/payments", query={"date": D("2026-10-10"), "total": "24.3"},
                 expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/payments", query={"date": "x", "total": "1"}, expect=422)

        def row(text):
            return self.select("select id from bank_rows where text=? order by rowid", text)[0]["id"]

        def of(row_id):
            return self.select("select transaction_id as id from bank_rows where id=?", row_id)[0]["id"]

        coop, shop, restaurant, pay = (row(t) for t in ("Coop Pronto", "Onlineshop Muster", "Restaurant",
                                                        "Gutschrift Arbeitgeber"))
        assert of(coop) == typed and pay
        booking = of(shop)
        self.req("Anna", "DELETE", f"/transactions/{typed}/bank-rows/{shop}", expect=404)
        self.req("Anna", "DELETE", f"/transactions/{booking}/bank-rows/{shop}", expect=200)
        self.req("Anna", "DELETE", f"/transactions/{booking}", expect=200)
        self.req("Anna", "GET", f"/accounts/{mine}/bank-rows", query={"unlinked": "true"}, expect=200)
        self.req("Anna", "POST", f"/bank-rows/{shop}/book", {"category_id": "nope"}, expect=404)
        self.req("Anna", "POST", f"/bank-rows/{shop}/book", {"category_id": salary}, expect=400)
        self.req("Anna", "POST", f"/bank-rows/{shop}/book", {"category_id": self.cat("SETTLE_UP")}, expect=400)
        self.req("Anna", "POST", f"/bank-rows/{shop}/book", {"category_id": dining}, expect=200)
        self.req("Anna", "POST", f"/bank-rows/{shop}/book", {"category_id": dining}, expect=400)
        self.req("Anna", "POST", "/bank-rows/nope/book", {"category_id": dining}, expect=404)
        other = self.req("Anna", "POST", "/transactions", {"account_id": his, "amount": 1, "category_id": dining},
                         expect=200)["id"]
        self.req("Anna", "POST", f"/transactions/{other}/bank-rows/{shop}", expect=400)
        self.req("Anna", "POST", f"/transactions/nope/bank-rows/{shop}", expect=404)
        self.req("Anna", "POST", f"/transactions/{typed}/bank-rows/nope", expect=404)
        self.req("Anna", "POST", f"/transactions/{typed}/bank-rows/{shop}", expect=200)
        self.req("Anna", "DELETE", f"/transactions/{typed}/bank-rows/{shop}", expect=200)
        self.req("Ben", "PUT", f"/transactions/{of(restaurant)}", {"items": [
            {"name": "Teller", "amount": 20, "category_id": dining}]}, expect=200)
        self.req("Ben", "PUT", f"/transactions/{of(restaurant)}", {"difference_accepted": True}, expect=200)

    def migros_import(self):
        self.step = "migros"
        data = migros(
            ("10.10.2026", "17:05:12", "89", "Spaghetti", "2", "3.80"),
            ("10.10.2026", "17:05:12", "89", "Windeln Gr. 4", "1", "17.90"),
            ("10.10.2026", "17:05:12", "89", "Tomaten", "1", "2.60"),
            ("11.10.2026", "09:00:00", "90", "Brot", "1", "3.20"),
            ("11.10.2026", "09:00:00", "90", "Cumulus Bon", "0", "-5.00"),
            ("11.10.2026", "09:00:00", "90", "Käse", "1", "12.00"),
            ("12.10.2026", "10:00:00", "91", "Retour", "-1", "-2.00"),
        )
        self.stack.ai(answer=json.dumps({"articles": [{"index": 0, "category": "Groceries", "tags": ["Velo"]},
                                                      {"index": 1, "category": "Healthcare"}]}))
        preview = self.import_("Anna", "/import/migros/preview", data, "m.csv", ai="1")
        self.asked()
        self.import_("Anna", "/import/migros/preview", data, "m.csv")
        self.stack.ai(status=500)
        self.import_("Anna", "/import/migros/preview", data, "m.csv", ai="1")
        self.asked()
        many = migros(*[("01.08.2026", "10:00:00", str(i), f"Artikel {i}", "1", "1.00") for i in range(201)])
        self.stack.ai(answer="{}")
        self.import_("Anna", "/import/migros/preview", many, "v.csv", ai="1")
        self.asked()
        self.import_("Lia", "/import/migros/preview", data, "m.csv", 403)
        for bad, expect in ((b"a;b\n", 400), ((MIGROS_HEADER + "\n").encode(), 400), (b"x" * (1024 * 1024 + 1), 400),
                            ((MIGROS_HEADER + "\n1;2\n").encode(), 400)):
            self.import_("Anna", "/import/migros/preview", bad, "m.csv", expect)
        self.import_("Anna", "/import/migros/preview", data, "m.csv", 400, choices="[1")
        self.import_("Anna", "/import/migros/preview", data, "m.csv", 400,
                     choices=json.dumps({"articles": {"brot": {"source": "change", "category_id": "nope"}}}))
        keys = [r["key"] for r in preview["receipts"]]
        payments = [p["id"] for r in preview["receipts"] for p in r["payments"]]
        if not payments:
            self.fail("SCRIPT migros", "no receipt found its payment")
        else:
            self.import_("Anna", "/import/migros", data, "m.csv", 400, choices=json.dumps(
                {"receipts": {keys[-1]: {"include": True, "payment": "00000000-0000-4000-8000-000000000000"}}}))
        dining, groceries = self.cat("DINING_OUT"), self.cat("GROCERIES")
        choices = {"articles": {"spaghetti": {"source": "change", "category_id": groceries, "tag_ids": []},
                                "brot": {"source": "change", "category_id": dining, "tag_ids": [self.ids["velo"]]},
                                "käse": {"source": "ai", "category_id": dining, "tag_ids": []}}}
        self.import_("Anna", "/import/migros", data, "m.csv", choices=json.dumps(choices))
        self.import_("Anna", "/import/migros/preview", data, "m.csv")
        self.import_("Anna", "/import/migros", data, "m.csv")
        self.ids["migros"] = data

        self.step = "article rules"
        self.req("Anna", "GET", "/article-rules/suggestions", expect=200)
        self.req("Lia", "GET", "/article-rules/suggestions", expect=403)
        waiting = self.select("select id from article_rule_suggestions order by name_key")
        if len(waiting) < 3:
            self.fail("SCRIPT article rules", f"only {len(waiting)} suggestions")
        self.req("Anna", "POST", f"/article-rules/suggestions/{waiting[0]['id']}/add", {}, expect=200)
        self.req("Anna", "DELETE", f"/article-rules/suggestions/{waiting[1]['id']}", expect=200)
        self.req("Anna", "DELETE", f"/article-rules/suggestions/{waiting[1]['id']}", expect=404)
        self.req("Anna", "POST", "/article-rules/suggestions/nope/add", {}, expect=404)
        self.req("Anna", "POST", "/article-rules/suggestions/add-all", expect=200)
        rule = self.req("Anna", "POST", "/article-rules", {"name": " Joghurt ", "category_id": groceries,
                                                           "tag_ids": [self.ids["velo"]]}, expect=200)["id"]
        self.req("Anna", "POST", "/article-rules", {"name": "JOGHURT", "category_id": groceries}, expect=400)
        self.req("Anna", "POST", "/article-rules", {"name": "  ", "category_id": groceries}, expect=400)
        self.req("Anna", "POST", "/article-rules", {"name": "y", "category_id": self.cat("SALARY")}, expect=400)
        self.req("Anna", "POST", "/article-rules", {"name": "y", "category_id": groceries, "tag_ids": ["nope"]},
                 expect=400)
        self.req("Anna", "PUT", f"/article-rules/{rule}", {"name": "Jogurt", "category_id": dining}, expect=200)
        self.req("Anna", "PUT", "/article-rules/nope", {"name": "y", "category_id": dining}, expect=404)
        for query in ({}, {"q": "jog"}):
            self.req("Anna", "GET", "/article-rules", query=query, expect=200)
        self.req("Anna", "DELETE", f"/article-rules/{rule}", expect=200)
        self.req("Anna", "DELETE", f"/article-rules/{rule}", expect=404)

    def used_categories(self):
        """"Used by ..." of a category in use, once with one of each kind and once with two."""
        self.step = "used categories"
        mine = self.account("Lohnkonto", "Anna")
        ben = self.account("Privat", "Ben")
        category = self.req("Anna", "POST", "/categories", {"name": "Benutzt", "type": "EXPENSE"}, expect=200)["id"]
        delete = lambda: self.req("Anna", "DELETE", f"/categories/{category}", expect=409)
        for n, account in ((1, mine), (2, ben)):
            who = "Anna" if n == 1 else "Ben"
            steps = (
                ("/import/rules", {"text": f"Regel {n}", "category_id": category}),
                ("/article-rules", {"name": f"Artikel {n}", "category_id": category}),
                ("/planned-costs", {"name": f"Kosten {n}", "category_id": category, "amount": 1, "frequency": "YEARLY",
                                    "due_month": 1, "owner_id": self.user(who)}),
                ("/budgets", {"category_id": category, "limit": 1}),
                ("/transactions", {"account_id": account, "items": [
                    {"name": "x", "amount": 1, "category_id": category}]}),
            )
            for path, body in steps:
                self.req(who, "POST", path, body, expect=200)
                delete()
        self.req("Anna", "PUT", f"/categories/{category}", {"type": "INCOME"}, expect=400)

    def boundaries(self):
        """Every limit a field has in Python's schemas: at its edge and one past it (Go's description names none)."""
        self.step = "boundaries"
        anna, ben = self.user("Anna"), self.user("Ben")
        mine, groceries = self.account("Lohnkonto", "Anna"), self.cat("GROCERIES")
        long = lambda n: ("secret" + "ä" * n)[:n]

        def edge(method, path, body, field, good, bad):
            for value in good:
                self.req("Anna", method, path, {**body, field: value}, expect=200)
            for value in bad:
                self.req("Anna", method, path, {**body, field: value}, expect=422)

        for path, at in (("/categories", "Grenze"), ("/tags", "Grenze")):
            base = {"name": at, "type": "EXPENSE"} if path == "/categories" else {"name": at}
            edge("POST", path, base, "name", [long(50), "  " + long(49) + "  "], [long(51), "   ", ""])
            edge("POST", path, {**base, "name": at + "2"}, "icon", ["x" * 8], ["x" * 9])
        wish = {"name": "w", "owner_id": anna}
        edge("POST", "/wishes", wish, "name", [long(120)], [long(121), " "])
        edge("POST", "/wishes", wish, "estimate", [0], [-0.01])
        edge("POST", "/wishes", wish, "best_price", [0], [-1])
        edge("POST", "/wishes", wish, "best_shop", [long(120)], [long(121)])
        edge("POST", "/wishes", wish, "notes", [long(1000)], [long(1001)])
        edge("POST", "/wishes", wish, "best_url", ["http://" + "x" * 993], ["http://" + "x" * 994, "HTTP://x", " http://x"])
        asset = {"name": "a", "price": 1, "purchase_date": D("2026-01-01"), "lifespan_years": 1, "owner_id": anna}
        edge("POST", "/assets", asset, "name", [long(300)], ["  "])
        edge("POST", "/assets", asset, "lifespan_years", [1, 100], [0, 101, 1.5])
        edge("POST", "/assets", asset, "price", [0.01], [0, -1])
        lease = {**asset, "kind": "LEASE", "lifespan_years": 100, "lease_rate": 1, "lease_months": 12}
        edge("POST", "/assets", lease, "lease_months", [1, 240], [0, 241])
        edge("POST", "/assets", lease, "lease_rate", [0], [-1])
        edge("POST", "/assets", lease, "lease_final", [0], [-1])
        edge("POST", "/assets", asset, "kind", ["PURCHASE"], ["RENT", "lease"])
        cost = {"name": "c", "category_id": groceries, "amount": 1, "frequency": "YEARLY", "due_month": 1,
                "owner_id": anna}
        edge("POST", "/planned-costs", cost, "due_month", [1, 12], [0, 13])
        edge("POST", "/planned-costs", cost, "amount", [0.01], [0])
        edge("POST", "/planned-costs", cost, "frequency", ["YEARLY"], ["WEEKLY"])
        budget = {"category_id": groceries, "limit": 1}
        edge("POST", "/budgets", budget, "limit", [0.01], [0, -1])
        edge("POST", "/budgets", budget, "period", ["YEARLY"], ["DAILY"])
        self.req("Anna", "POST", "/budgets", {**budget, "tag_id": "x"}, expect=422)
        self.req("Anna", "POST", "/budgets", {"limit": 1}, expect=422)
        split = self.one("select id from splits where name='Halb'")
        edge("PUT", f"/splits/{split}", {"name": "Halb"}, "shares", [{anna: 0, ben: 100}],
             [{anna: -1, ben: 101}, {anna: 49.5, ben: 50.5}])
        self.req("Anna", "PUT", f"/splits/{split}", {"name": " ", "shares": {anna: 50, ben: 50}}, expect=422)
        item = {"name": "i", "amount": 1, "category_id": groceries}
        booking = {"account_id": mine}
        edge("POST", "/transactions", booking, "items", [[item] * 100, [{**item, "name": long(120)}]],
             [[item] * 101, [{**item, "name": long(121)}], [{**item, "name": " "}]])
        plain = {**booking, "amount": 1, "category_id": groceries}
        edge("POST", "/transactions", plain, "reference", [long(200)], [long(201)])
        edge("POST", "/transactions", plain, "description", [long(5000), "a\u0000b", "\U0001F6B2 ü"], [])
        edge("POST", "/transactions", plain, "date", [D("2026-10-01"), D("2026-10-01T10:11:12.123456+02:00"),
                                                     D("2026-10-01 10:11"), D("2026-10-01t10:11:12z")],
             ["01.10.2026", "2026-13-01", "soon"])
        edge("POST", f"/users/{anna}/emails", {}, "address", [], ["a@" + "x" * 250 + ".ch"])
        edge("POST", "/reports/ask", {}, "question", [], [long(301), " "])
        for limit in (0, -1):
            self.req("Anna", "GET", "/common/expenses", query={"limit": limit}, expect=422)
        for query in ({"skip": -1}, {"limit": -1}, {"limit": 0}, {"skip": "x"}):
            self.req("Anna", "GET", f"/accounts/{mine}/transactions", query=query)
        for text in ("{", "[1]", "null", '"x"', "{}"):
            self.req("Anna", "POST", "/transactions", raw=text.encode(), headers={"Content-Type": "application/json"},
                     expect=422)
        self.req("Anna", "POST", "/transactions", expect=422)

    # -- receipts, mails, photos

    def receipt(self, **over):
        answer = {"shop": "Sportladen", "date": D("2026-10-20"), "total": 45.5, "items": [
            {"name": "Jogurt", "amount": 3.5, "category": "Groceries", "tags": ["Velo", "nichts"]},
            {"name": "Pumpe", "amount": "CHF 41,00", "category": "???"}]}
        return json.dumps({**answer, **over})

    def receipts(self):
        self.step = "receipts"
        self.req("Anna", "GET", "/receipts/status", expect=200)
        self.stack.ai(answer=self.receipt())
        read = lambda name, data, expect=200: self.req("Anna", "POST", "/receipts/read", files=upload(name, data),
                                                       expect=expect)
        read("a.png", picture(seed=3))
        read("a.jpg", picture("JPEG", (2400, 900), 4))
        self.asked()
        read("a.pdf", pdf([["Muster AG", "Brot 3.50", "Total CHF 3.50"]]))
        self.asked(pdf=True)
        read("s.pdf", pdf([[]] * 6, scanned=True))
        read("m.eml", mail("shop@example.ch", "<r@example.ch>", body="Tel. 044 123 45 67\nTotal CHF 9.00\n"))
        self.asked()
        read("a.txt", b"hello", 400)
        read("a.pdf", b"%PDF-1.4\nbroken", 400)
        read("a.png", b"\x89PNG\r\n\x1a\n" + b"\0" * (10 * 1024 * 1024), 400)
        self.stack.ai(status=500)
        read("a.png", picture(seed=5), 502)
        self.stack.ai(answer="no json at all")
        read("a.png", picture(seed=6), 502)
        self.stack.ai(no_schema=True, answer=self.receipt(total=None))
        read("a.png", picture(seed=7))
        self.asked()

        self.step = "ask"
        ask = lambda question, expect=200, **over: self.req(
            "Anna", "POST", "/reports/ask", {"question": question, **over}, expect=expect)
        self.stack.ai(answer=json.dumps({"kind": "expense", "category": "Dining Out", "tag": None,
                                         "from": D("2026-10"), "to": D("2026-10"), "compare": True}))
        ask("Wie viel auswärts essen?")
        ask("x", user_id=self.user("Lia"))
        ask("x", 404, user_id="nope")
        ask("  ", 422)
        ask("secret" + "x" * 400, 422)
        self.asked()
        self.stack.ai(answer=json.dumps({"kind": "unknown", "category": None, "tag": None}))
        ask("Unsinn")
        self.stack.ai(status=500)
        ask("Wieder", 502)
        self.asked()

    def inbound(self, raw, secret=INBOUND, expect=200):
        return self.req(None, "POST", "/inbound", raw=raw, headers={
            "X-Inbound-Secret": secret, "Content-Type": "message/rfc822", "Accept-Language": self.lang}, expect=expect)

    def mails(self):
        self.step = "mail addresses"
        anna, ben = self.user("Anna"), self.user("Ben")
        add = lambda who, user, address, expect=200: self.req(who, "POST", f"/users/{user}/emails",
                                                               {"address": address}, expect=expect)
        add("Anna", anna, " Anna@Example.ch ")
        add("Anna", ben, "ben@example.ch")
        add("Anna", ben, "ANNA@example.ch", 400)
        add("Anna", ben, "not an address", 400)
        add("Anna", "nope", "x@example.ch", 404)
        add("Lia", ben, "x@example.ch", 403)
        spare = add("Anna", ben, "weg@example.ch")["id"]
        self.req("Anna", "DELETE", f"/emails/{spare}", expect=200)
        self.req("Anna", "DELETE", f"/emails/{spare}", expect=404)
        self.req("Anna", "GET", "/emails", expect=200)
        self.req("Lia", "GET", "/emails", expect=403)

        self.step = "inbound"
        attached = ("rechnung.pdf", "application/pdf", pdf([["Total CHF 12.50"]]))
        first = mail("Anna <anna@example.ch>", "<m1@example.ch>", "WG: =?utf-8?q?Quittung_f=C3=BCr?= uns",
                     attached=attached)
        self.inbound(first, "wrong", 401)
        self.inbound(b"x" * (10 * 1024 * 1024 + 1), expect=413)
        self.inbound(mail("stranger@example.ch", "<s@example.ch>"), expect=403)
        self.inbound(b"not a mail", expect=403)
        one = self.inbound(first)["id"]
        self.inbound(first)
        two = self.inbound(mail("ben@example.ch", "<m2@example.ch>", "Zweite / Mail"))["id"]
        three = self.inbound(mail("anna@example.ch", "<m3@example.ch>", "Dritte"))["id"]
        self.req("Anna", "GET", "/inbox", expect=200)
        self.req("Lia", "GET", "/inbox", expect=403)
        self.req("Anna", "DELETE", f"/inbox/{three}", expect=200)
        self.req("Anna", "DELETE", f"/inbox/{three}", expect=404)
        self.stack.ai(answer=self.receipt())
        release = lambda who, what, expect=200: self.req(who, "POST", f"/inbox/{what}/release", expect=expect)
        a = release("Anna", one)["attachment_id"]
        b = release("Ben", one)["attachment_id"]
        release("Anna", "nope", 404)
        self.asked()
        mine = self.account("Lohnkonto", "Anna")
        dining = self.cat("DINING_OUT")
        self.req("Anna", "POST", "/transactions", {"account_id": mine, "amount": 12.5, "category_id": dining,
                                                   "attachment_ids": [a]}, expect=200)
        self.req("Ben", "POST", "/transactions", {"account_id": self.account("Privat", "Ben"), "amount": 12.5,
                                                  "category_id": dining, "attachment_ids": [b]}, expect=409)
        release("Anna", one, 404)
        self.ids["mail"] = two

        self.step = "photos"
        jpg, png = picture("JPEG", (900, 1600), 8), picture(seed=9)
        def shoot(who, data, expect=200, name="p.jpg", **form):
            # The rows are compared once the background reading is done
            made = self.req(who, "POST", "/inbox/photos", files=upload(name, data), data=form or None, expect=expect,
                            rows=False)
            self.settle()
            self.rows(f"{who} POST /inbox/photos")
            return made
        self.stack.ai(answer=self.receipt())
        p1 = shoot("Anna", jpg)["id"]
        p2 = shoot("Ben", png, name="p.png")["id"]
        p3 = shoot("Anna", jpg)["id"]
        p4 = shoot("Anna", picture(seed=10), ai="0")["id"]
        shoot("Anna", pdf([["x"]]), 400, "p.pdf")
        shoot("Lia", png, 403)
        self.stack.ai(status=500)
        p5 = shoot("Anna", picture(seed=11))["id"]
        self.stack.take("ai")
        self.rows("photos")
        self.req("Anna", "GET", "/inbox/photos", expect=200)
        for p in (p1, p2, p4):
            self.req("Anna", "GET", f"/inbox/photos/{p}/thumbnail", expect=200)
        self.req("Anna", "GET", "/inbox/photos/nope/thumbnail", expect=404)
        self.stack.ai(answer=self.receipt())
        for p in (p1, p1, p4, p5):
            opened = self.req("Anna", "POST", f"/inbox/photos/{p}/open", expect=200)
        self.asked()
        self.req("Anna", "POST", "/inbox/photos/nope/open", expect=404)
        self.req("Anna", "DELETE", f"/inbox/photos/{p3}", expect=200)
        self.req("Anna", "DELETE", f"/inbox/photos/{p3}", expect=404)
        self.req("Anna", "POST", "/transactions", {"account_id": mine, "amount": 45.5, "category_id": dining,
                                                   "attachment_ids": [opened["attachment_id"]]}, expect=200)
        self.req("Anna", "GET", "/inbox/photos", expect=200)
        self.ids["photo"] = p2

    def inventory(self):
        self.step = "inventory"
        receipt, asset = self.ids["receipt"], self.ids["own_asset"]
        self.stack.take("inv")
        for who, path, expect in (
            ("Anna", f"/inventory/transactions/{receipt}", 200), ("Anna", "/inventory/transactions/nope", 404),
            ("Ben", f"/inventory/transactions/{self.ids['first']}", 404), ("Anna", f"/inventory/assets/{asset}", 200),
            ("Anna", "/inventory/assets/nope", 404), ("Lia", f"/inventory/assets/{asset}", 403),
        ):
            self.req(who, "GET", path, expect=expect)
        links = lambda expect=200, **query: self.req("Anna", "GET", "/inventory/links", query=query, expect=expect)
        links(transaction=self.ids["bought"])
        links(asset=asset)
        links(422)
        links(422, transaction=receipt, asset=asset)
        links(404, transaction="nope")
        links(404, asset="nope")
        self.asked("inv")
        for mode in ({"status": 500}, {"status": 401}, {"status": 302}, {"raw": "not json"}, {"raw": "{}"}):
            self.stack.inv(**mode)
            links(asset=asset)
        self.stack.inv()
        self.stack.take("inv")

    def export(self):
        self.step = "export"
        for who in ("Anna", "Ben", "Lia"):
            self.req(who, "GET", "/export/analysis.zip", expect=200)

    def removal(self):
        self.step = "removal"
        mx, half = self.user("Max"), self.ids["half"]
        anna = self.user("Anna")
        maxs = self.account("Max Konto", "Max")
        self.req("Max", "PUT", f"/shares/{anna}", {"level": "EDIT"}, expect=200)
        dining = self.cat("DINING_OUT")
        self.req("Max", "POST", "/transactions", {"account_id": maxs, "amount": 9, "category_id": dining}, expect=200)
        asset = self.req("Anna", "POST", "/assets", {"name": "Gitarre", "price": 500, "purchase_date": "2025-01-01",
                                                     "lifespan_years": 5, "owner_id": mx}, expect=200)["id"]
        cost = self.req("Anna", "POST", "/planned-costs", {"name": "Abo", "category_id": dining, "amount": 60,
                                                           "frequency": "YEARLY", "due_month": 1, "owner_id": mx},
                        expect=200)["id"]
        self.req("Max", "POST", "/wishes", {"name": "Spiel", "owner_id": mx}, expect=200)
        self.req("Anna", "DELETE", f"/users/{mx}", expect=409)
        self.stack.ctl("remove", name="Max")
        self.stack.ctl("remove", name="Rudi")
        self.req("Anna", "GET", "/users", expect=200)
        self.req("Anna", "GET", "/users/removed", expect=200)
        self.req("Lia", "GET", "/users/removed", expect=403)
        self.req("Lia", "DELETE", f"/users/{mx}", expect=403)
        self.req("Anna", "DELETE", "/users/nope", expect=404)
        self.req("Anna", "GET", f"/accounts/{maxs}/transactions", expect=403)
        self.req("Anna", "GET", "/accounts", expect=200)
        self.req("Anna", "GET", f"/users/{mx}/items")
        self.req("Anna", "DELETE", f"/users/{mx}", expect=409)
        items = [{"kind": "asset", "id": asset, "to": f"owner:{mx}"}, {"kind": "planned", "id": cost, "to": "delete"}]
        self.req("Anna", "DELETE", f"/users/{mx}", {"items": items}, expect=400)
        items[0]["to"] = f"split:{half}"
        self.req("Anna", "DELETE", f"/users/{mx}", {"items": items}, expect=200)
        self.req("Anna", "GET", "/users/removed", expect=200)

    def session(self):
        self.ids = {}
        for part in (self.guards, self.family, self.categories_and_tags, self.accounts, self.splits, self.bookings,
                     self.files, self.investments, self.budgets, self.sharing, self.common, self.wishes,
                     self.child_and_reports, self.month_check, self.imports, self.bank_import, self.migros_import,
                     self.receipts, self.mails, self.inventory, self.export, self.removal, self.used_categories,
                     self.boundaries):
            part()
            print(f"  {self.name}: {part.__name__} done, {len(self.diffs)} difference(s) so far", flush=True)
        self.step = "end"
        self.rows("the session", once=True)

    # -- every GET

    def views(self):
        """Every GET route for every person, over what Python's database holds."""
        self.step = "views"
        ids = {name: [r["id"] for r in self.select(f"select id from {name} order by rowid")] for name in (
            "users", "accounts", "transactions", "assets", "attachments", "inbox_photos")}
        people = [r["username"] for r in self.select("select username from users where is_active=1 order by rowid")]
        for who in people:
            for path in ("/me", "/users", "/users/removed", "/accounts", "/budgets", "/categories",
                         "/categories/usage", "/tags", "/tags/usage", "/splits", "/common/balance",
                         "/common/expenses", "/settlements", "/common/overview", "/planned-costs", "/assets",
                         "/wishes", "/wishes/family-plan", "/reports/summary", "/my-costs", "/export/analysis.zip",
                         "/import/schema", "/import/rules", "/article-rules", "/article-rules/suggestions", "/emails",
                         "/inbox", "/inbox/photos", "/shares", "/receipts/status"):
                self.req(who, "GET", path)
            for user in ids["users"]:
                self.req(who, "GET", "/budgets", query={"user_id": user})
                self.req(who, "GET", "/reports/summary", query={"user_id": user, "range": "all"})
                self.req(who, "GET", f"/users/{user}/items")
            for account in ids["accounts"]:
                for path in ("transactions", "bank-rows", "month-check"):
                    self.req(who, "GET", f"/accounts/{account}/{path}")
                self.req(who, "GET", f"/accounts/{account}/payments", query={"date": D("2026-10-10"), "total": "24.3"})
            for transaction in ids["transactions"]:
                self.req(who, "GET", f"/transactions/{transaction}")
            for transaction in ids["transactions"][::3]:
                self.req(who, "GET", f"/inventory/transactions/{transaction}")
            for asset in ids["assets"]:
                self.req(who, "GET", f"/assets/{asset}")
                self.req(who, "GET", f"/inventory/assets/{asset}")
            for attachment in ids["attachments"]:
                self.req(who, "GET", f"/attachments/{attachment}")
            for photo in ids["inbox_photos"]:
                self.req(who, "GET", f"/inbox/photos/{photo}/thumbnail")
        self.stack.take("inv")
        print(f"  {self.name}: {len(people)} people done, {len(self.diffs)} difference(s)", flush=True)

    # -- after the swap

    def swapped(self):
        self.step = "swapped"
        self.views()
        self.step = "swapped, changes"
        mine = self.account("Lohnkonto", "Anna")
        dining = self.cat("DINING_OUT")
        statement, data = self.ids["statement"], self.ids["migros"]
        self.req("Anna", "PUT", f"/transactions/{self.ids['first']}", {"description": "nach dem Tausch"}, expect=200)
        self.req("Anna", "POST", "/transactions", {"account_id": mine, "amount": 4.05, "category_id": dining},
                 expect=200)
        known = self.import_("Anna", "/import/preview", statement, "konto.csv")
        if known["ok"] or known["errors"]:
            self.fail("swapped", f"the bank file is not all known: {known['ok']} new, {known['errors']} errors")
        self.import_("Anna", "/import", statement, "konto.csv")
        again = self.import_("Anna", "/import/migros/preview", data, "m.csv")
        states = {r["status"] for r in again["receipts"]}
        if states - {"imported", "error"}:
            self.fail("swapped", f"the Migros file is not all known: {states}")
        self.import_("Anna", "/import/migros", data, "m.csv")
        self.inbound(mail("anna@example.ch", "<m1@example.ch>"))
        self.stack.ai(answer=self.receipt())
        self.req("Anna", "POST", f"/inbox/{self.ids['mail']}/release", expect=200)
        self.req("Anna", "POST", f"/inbox/photos/{self.ids['photo']}/open", expect=200)
        self.asked()
        self.req("Anna", "DELETE", f"/assets/{self.ids['common_asset']}", expect=200)
        self.req("Anna", "DELETE", f"/accounts/{self.account('Bargeld', 'Anna')}", expect=200)
        self.rows("the swapped changes", once=True)
        for who in ("Anna", "Ben", "Lia"):
            self.req(who, "GET", "/export/analysis.zip", expect=200)


# --- the modes --------------------------------------------------------------------------------------------------------


def people(stack, lang):
    stack.ctl("clear")
    stack.ctl("down", on=0)
    for name, (role, access) in PEOPLE.items():
        stack.ctl("add", name=name, role=role, access=int(access), language=lang, theme="aurora")
    stack.ai(), stack.inv()
    stack.take("ai"), stack.take("inv")


def new_compare(stack, name, lang, patterns, routes):
    session = Session(stack, name, patterns, routes)
    session.lang = lang
    return session


def run_session(stack, a, lang, patterns):
    data = Path(a.tmp) / f"session-{lang}"
    people(stack, lang)
    stack.start("py", data / "py")
    stack.start("go", data / "go")
    session = new_compare(stack, f"session {lang}", lang, patterns, route_list(stack))
    session.session()
    stack.stop_all()
    return session


def limits(stack, a, lang, session):
    """Refusals that need other settings, or reads used up: on copies of a session's data."""
    data = Path(a.tmp) / f"session-{lang}"
    base = Path(a.tmp) / f"limits-{lang}"
    for side in ("py", "go"):
        copy_data(data / side, base / side)

    def both(**settings):
        stack.stop_all()
        people_only()
        stack.start("py", base / "py", **settings)
        stack.start("go", base / "go", **settings)

    def people_only():
        stack.ctl("remove", name="Max"), stack.ctl("remove", name="Rudi")
        stack.take("ai")

    def sql(statement, *args):
        for side in ("py", "go"):
            con = sqlite3.connect(base / side / "budget.db")
            with con:
                con.execute(statement, args)
            con.close()

    session.step = "off"
    png = picture(seed=20)
    both(INFOMANIAK_AI_TOKEN="", INBOUND_SECRET="")
    session.req("Anna", "GET", "/receipts/status", expect=200)
    session.req("Anna", "POST", "/receipts/read", files=upload("a.png", png), expect=400)
    session.req("Anna", "POST", "/reports/ask", {"question": "x"}, expect=400)
    session.inbound(mail("anna@example.ch", "<off@example.ch>"), expect=503)
    session.req("Anna", "POST", f"/inbox/{session.ids['mail']}/release", expect=200)
    session.req("Anna", "POST", "/inbox/photos", files=upload("p.png", png), expect=200, rows=False)
    session.settle(("reading",))
    session.rows("photo with the AI off")
    session.req("Anna", "POST", f"/inbox/photos/{session.ids['photo']}/open", expect=200)

    session.step = "used up"
    anna = session.user("Anna")
    both(RECEIPT_AI_READS_PER_HOUR="1")
    stack.ai(answer=session.receipt())
    session.settle(("reading",))

    def reads(who, user, minutes_ago):
        sql("delete from receipt_reads where user_id in (?, ?)", session.py_text(user), user)
        stamp = (datetime.now(timezone.utc) - timedelta(minutes=minutes_ago)).strftime("%Y-%m-%d %H:%M:%S.%f")
        for side, one in (("py", user), ("go", session.p2g.get(user, user))):
            con = sqlite3.connect(base / side / "budget.db")
            with con:
                con.execute("delete from receipt_reads where user_id=?", (one,))
                con.execute("insert into receipt_reads (id, user_id, read_at) values (?, ?, ?)",
                            (f"{int(minutes_ago):08d}-0000-4000-8000-{who:0>12}", one, stamp))
            con.close()

    for minutes_ago in (10.5, 59.5):
        reads("1", anna, minutes_ago)
        session.req("Anna", "POST", "/receipts/read", files=upload("a.png", png), expect=429)
        session.req("Anna", "POST", "/reports/ask", {"question": "x"}, expect=429)
    session.req("Anna", "POST", "/inbox/photos", files=upload("p.png", picture(seed=21)), expect=200, rows=False)
    session.settle(("reading",))
    session.rows("photo with the reads used up")
    session.req("Anna", "GET", "/inbox/photos", expect=200)
    stack.stop_all()


def run_swapped(stack, a, first, lang, patterns):
    data = Path(a.tmp) / f"session-{lang}"
    people_again(stack, lang)
    # Python runs on what Go wrote, Go on what Python wrote
    stack.start("py", data / "go")
    stack.start("go", data / "py")
    session = new_compare(stack, f"swapped {lang}", lang, patterns, route_list(stack))
    session.ids = {k: (first.p2g.get(v, v) if isinstance(v, str) else v) for k, v in first.ids.items()}
    session.p2g, session.g2p = dict(first.g2p), dict(first.p2g)
    session.swapped()
    stack.stop_all()
    return session


def people_again(stack, lang):
    """The people as the session left them: Max deleted and Rudi removed have no access."""
    people(stack, lang)
    stack.ctl("remove", name="Max")
    stack.ctl("remove", name="Rudi")


# Lia is a child with an allowance, accounts, bookings, a budget and a wish of her own
HIDE = ("update users set privacy_enabled=1 where username='Lia'",)
UNSHARE = (
    "delete from shares where owner_id=(select id from users where username='Lia')"
    " and grantee_id=(select id from users where username='Anna')",
    "insert into shares (id, owner_id, grantee_id, level) select '11111111-1111-4111-8111-111111111111', l.id, a.id,"
    " 'NONE' from users l, users a where l.username='Lia' and a.username='Anna'",
)
# (name, what is changed in both databases, whether Anna and Ben may then see Lia's bookings)
ROUNDS = (
    ("", (), None),
    (", a child hides their money", HIDE, (403, 403)),
    (", hidden and not shared with Anna", HIDE + UNSHARE, (403, 403)),
    (", not shared with Anna", UNSHARE, (403, 200)),
)


def run_views(stack, a, lang, patterns):
    """Both read the same data (Python's from the session): every GET, with the same ids, byte for byte where it is."""
    source = Path(a.tmp) / f"session-{lang}" / "py"
    found = []
    for number, (name, changes, sight) in enumerate(ROUNDS):
        base = Path(a.tmp) / f"views-{lang}-{number}"
        for side in ("py", "go"):
            copy_data(source, base / side)
            con = sqlite3.connect(base / side / "budget.db")
            with con:
                for statement in changes:
                    con.execute(statement)
            con.close()
        people_again(stack, lang)
        stack.start("py", base / "py")
        stack.start("go", base / "go")
        session = new_compare(stack, f"same data {lang}{name}", lang, patterns, route_list(stack))
        session.own_ids = False
        if sight:
            lia = session.user("Lia")
            for table, column in (("accounts", "user_id"), ("budgets", "user_id"), ("wishes", "owner_id")):
                if not session.select(f"select id from {table} where {column}=?", lia):
                    session.fail("SCRIPT", f"the child has no {table} to hide")
            theirs = session.account("Jugendkonto", "Lia")
            if not session.select("select id from transactions where account_id=?", theirs):
                session.fail("SCRIPT", "the child has no bookings to hide")
            session.step = "sight"
            for who, expect in zip(("Anna", "Ben"), sight):
                session.req(who, "GET", f"/accounts/{theirs}/transactions", expect=expect)
        session.views()
        session.rows("the views", once=True)
        stack.stop_all()
        print(f"  {session.name}: done, {len(session.diffs)} difference(s)", flush=True)
        found.append(session)
    return found


# --- crossing over ----------------------------------------------------------------------------------------------------


def crossover(stack, a, lang, order, patterns, report):
    """One data folder by turns. At each stop: what was there before is still there and known, then new things."""
    folder = Path(a.tmp) / f"crossover-{'-'.join(order)}"
    people(stack, lang)
    http = stack.http
    files = []  # (stop, kind, bytes)
    balances = None
    routes = []

    def call(who, method, path, expect=200, **kw):
        headers = kw.pop("headers", {})
        if who:
            headers["Authorization"] = f"Bearer tok-{who}"
        r = http.request(method, stack.base[side] + "/api/v1" + path, headers=headers, **kw)
        if r.status_code != expect:
            report.append(f"[crossover {'-'.join(order)}] stop {stop} {side} {method} {path}: "
                          f"{r.status_code} {r.text[:300]}")
        return r.json() if r.headers.get("content-type", "").startswith("application/json") else r.content

    def snapshot():
        out = {}
        for account in call("Anna", "GET", "/accounts"):
            listed = call("Anna", "GET", f"/accounts/{account['id']}/transactions", params={"limit": 1000})
            out[account["name"]] = (account["balance"], account["open_points"], account["not_confirmed"],
                                    sorted((t["id"], t["amount"]) for t in listed))
        return out

    for stop, side in enumerate(order, 1):
        stack.start(side, folder)
        if stop == 1:
            call("Anna", "GET", "/me")
            call("Anna", "POST", "/accounts", json={"name": "Konto", "type": "BANK", "iban": IBAN_A})
            call("Anna", "POST", f"/users/{call('Anna', 'GET', '/me')['id']}/emails", json={"address": "a@example.ch"})
        if balances is not None:
            now = snapshot()
            if now != balances:
                report.append(f"[crossover] stop {stop} {side}: balances or bookings changed: {now} / {balances}")
            export = call("Anna", "GET", "/export/analysis.zip")
            assert export[:2] == b"PK"
        account = call("Anna", "GET", "/accounts")[0]["id"]
        categories = {c["default_key"]: c["id"] for c in call("Anna", "GET", "/categories") if c["default_key"]}
        for earlier, kind, data in files:
            path = "/import/preview" if kind == "bank" else "/import/migros/preview"
            seen = call("Anna", "POST", path, files=upload(f"{kind}.csv", data))
            if kind == "bank":
                states = [r["status"] for r in seen["rows"]]
                again = call("Anna", "POST", "/import", files=upload("bank.csv", data))
                new = again["imported"]
            else:
                states = [r["status"] for r in seen["receipts"]]
                again = call("Anna", "POST", "/import/migros", files=upload("m.csv", data))
                new = again["onto_payments"] + again["booked"]
            wanted = "duplicate" if kind == "bank" else "imported"
            if set(states) != {wanted} or new:
                report.append(f"[crossover] stop {stop} {side}: the {kind} file of stop {earlier}: {states}, "
                              f"{new} booked again")
            else:
                routes.append(f"stop {stop} {side}: {kind} file of stop {earlier} ({order[earlier - 1]}) all {wanted}")
        month = 3 + stop
        for amount in (10.05, 0.1, 33.335):
            call("Anna", "POST", "/transactions", json={"account_id": account, "amount": amount,
                                                        "category_id": categories["DINING_OUT"],
                                                        "date": D(f"2026-0{month}-02")})
        statement = bank(
            (IBAN_A, f"2026-0{month}-10", f"Einkauf Laden {stop} 09.0{month}.2026, 08:45, Debit Mastercard-Nr. 1234",
             "-21.30", f"{stop}00.00"),
            (IBAN_A, f"2026-0{month}-11", f"Zahlung {stop}", "-15.60", f"{stop}10.00"),
            (IBAN_A, f"2026-0{month}-25", "Lohn", "4000.00", f"{stop}20.00"),
        )
        done = call("Anna", "POST", "/import", files=upload("bank.csv", statement))
        if done.get("imported") != 3:
            report.append(f"[crossover] stop {stop} {side}: bank import {done}")
        files.append((stop, "bank", statement))
        receipts = migros(
            (f"09.0{month}.2026", "17:00:00", str(stop), "Brot", "1", "3.20"),
            (f"09.0{month}.2026", "17:00:00", str(stop), "Milch", "2", "18.10"),
            (f"12.0{month}.2026", "12:00:00", str(100 + stop), f"Ding {stop}", "1", "7.45"),
        )
        done = call("Anna", "POST", "/import/migros", files=upload("m.csv", receipts))
        if done.get("onto_payments") != 1 or done.get("booked") != 1:
            report.append(f"[crossover] stop {stop} {side}: Migros import {done}")
        files.append((stop, "migros", receipts))
        stack.ai(answer=json.dumps({"shop": f"Laden {stop}", "date": "2026-10-01", "total": 9.5, "items": []}))
        photo = call("Anna", "POST", "/inbox/photos", files=upload("p.jpg", picture("JPEG", seed=30 + stop)))
        for _ in range(100):
            listed = call("Anna", "GET", "/inbox/photos")
            if all(p["read_state"] == "read" for p in listed if p["id"] == photo["id"]):
                break
            time.sleep(0.1)
        r = http.post(stack.base[side] + "/api/v1/inbound", content=mail("a@example.ch", f"<c{stop}@example.ch>"),
                      headers={"X-Inbound-Secret": INBOUND, "Content-Type": "message/rfc822"})
        if r.status_code != 200 or r.json()["status"] != "stored":
            report.append(f"[crossover] stop {stop} {side}: mail {r.status_code} {r.text[:200]}")
        # What the stop before left in the inbox is opened and booked by this one
        if stop > 1:
            listed = call("Anna", "GET", "/inbox/photos")
            old = listed[0]
            if old["read_state"] != "read" or old["shop"] != f"Laden {stop - 1}":
                report.append(f"[crossover] stop {stop} {side}: photo of the stop before: {old}")
            call("Anna", "GET", f"/inbox/photos/{old['id']}/thumbnail")
            opened = call("Anna", "POST", f"/inbox/photos/{old['id']}/open")
            waiting = sorted(call("Anna", "GET", "/inbox"), key=lambda m: m["received_at"])
            released = call("Anna", "POST", f"/inbox/{waiting[0]['id']}/release")
            for attachment in (opened["attachment_id"], released["attachment_id"]):
                booked = call("Anna", "POST", "/transactions", json={
                    "account_id": account, "amount": 9.5, "category_id": categories["GROCERIES"],
                    "date": D(f"2026-0{month}-13"), "attachment_ids": [attachment]})
                call("Anna", "GET", f"/attachments/{attachment}")
                assert booked
            again = http.post(stack.base[side] + "/api/v1/inbound",
                              content=mail("a@example.ch", f"<c{stop - 1}@example.ch>"),
                              headers={"X-Inbound-Secret": INBOUND, "Content-Type": "message/rfc822"})
            if again.json().get("status") != "duplicate":
                report.append(f"[crossover] stop {stop} {side}: the mail of the stop before: {again.text[:200]}")
        balances = snapshot()
        routes.append(f"stop {stop} {side}: balances {[(n, b[0], b[1], len(b[3])) for n, b in balances.items()]}")
        stack.take("ai")
        stack.stop(side, kill=stop == 2)
    con = sqlite3.connect(folder / "budget.db")
    twice = con.execute("select reference, count(*) from transactions where reference is not null "
                        "group by reference having count(*) > 1").fetchall()
    twice += con.execute("select reference, count(*) from bank_rows group by reference having count(*) > 1").fetchall()
    if twice:
        report.append(f"[crossover] booked twice: {twice}")
    if con.execute("pragma foreign_key_check").fetchall() or con.execute("pragma integrity_check").fetchone()[0] != "ok":
        report.append("[crossover] the database is broken")
    con.close()
    for line in routes:
        print("  " + line)


# --- the deliberate differences ---------------------------------------------------------------------------------------


# What each line of `deliberate` must answer: (Python's status, Go's) and, where the statuses are alike but the answers
# aren't, a pattern for each answer. Alike statuses without patterns mean equal answers.
EXPECTED = {
    "strict: an amount as text": (200, 422),
    "strict: true as an amount": (200, 422),
    "strict: 1 for true": (200, 422),
    "strict: a booking date as a number": (200, 422),
    "strict: total=' 1' of payments": (200, 422),
    "strict: a day with a time": (200, 422),
    "strict: split percentage as text": (400, 422),
    "strict: 5.0 years": (200, 422),
    "whole amounts": (200, 200, r'"balance":-?\d+\.0,', r'"balance":-?\d+,'),
    "login before the body": (422, 401),
    "null changes nothing: users": (500, 200),
    "null changes nothing: category name": (500, 200),
    "null changes nothing: tag name": (500, 200),
    "null changes nothing: account name": (500, 200),
    "null changes nothing: booking date": (500, 200),
    "null changes nothing: budget limit": (500, 200),
    "account type null": (422, 200),
    "HEAD on a route": (405, 200),
    "HEAD on a file": (405, 200),
    "malformed Range": (400, 416),
    "Range beyond the file": (416, 416, r"^416 $", r"failed to overlap"),
    "broken form, not logged in": (400, 401),
    "broken form, logged in": (400, 422),
    "slash at the end": (307, 404),
    "/docs": (200, 404),
    "/redoc": (200, 404),
    "malformed cookie": (401, 401),
    "unknown method": (405, 405),
    "limit beyond 64 bits": (500, 422),
    "broken JSON in an import": (400, 400),
    "number with a huge exponent in a bank file": (500, 200),
    "price that rounds to 0.00": (500, 422),
    "lease ending after 9999": (500, 500),
    "the list of investments afterwards": (500, 200),
    "remove a person, delete their tagged investment": (500, 200),
    "receipt mail: two From headers": (403, 403),
    "receipt mail: unclosed quote then From": (200, 403),
    "receipt mail: name in gb2312": (200, 200),
    "receipt mail: name in utf-7": (200, 403),
    "receipt mail: name in iso-2022-jp": (200, 403),
    "receipt mail: an empty From beside the own one": (200, 403),
    "receipt mail: blank inside the address": (200, 403),
    "receipt mail: a group": (200, 403),
    "a receipt mail as a file, its text in x-nope": (500, 400),
    "a receipt mail as a file, its text in utf-7": (200, 400),
    "item person empty text": (500, 500),
}


def deliberate(stack, a, report):
    """Each line of the spec's list, shown with what each backend answers, and judged against EXPECTED. Returns what
    is not as expected."""
    wrong, judged = [], set()
    base = Path(a.tmp) / "deliberate"
    people(stack, "en")
    stack.start("py", base / "py")
    stack.start("go", base / "go")
    ids = {}

    def call(side, who, method, path, **kw):
        headers = kw.pop("headers", {})
        if who:
            headers.setdefault("Authorization", f"Bearer tok-{who}")
        if not path.startswith("//"):
            path = "/api/v1" + path
        else:
            path = path[1:]
        r = stack.http.request(method, stack.base[side] + path, headers=headers, **kw)
        return r

    def short(r):
        text = r.text if r.headers.get("content-type", "").startswith(("application/json", "text/")) else \
            f"<{len(r.content)} bytes>"
        return f"{r.status_code} {text[:200]}"

    def setup(side):
        for name in ("Anna", "Ben", "Lia", "Tim"):
            call(side, name, "GET", "/me")
        users = {u["username"]: u["id"] for u in call(side, "Anna", "GET", "/users").json()}
        call(side, "Anna", "PUT", f"/users/{users['Lia']}", json={"has_allowance": True})
        account = call(side, "Anna", "POST", "/accounts", json={"name": "K", "iban": IBAN_A}).json()["id"]
        categories = {c["default_key"]: c["id"] for c in call(side, "Anna", "GET", "/categories").json()
                      if c["default_key"]}
        tag = call(side, "Anna", "POST", "/tags", json={"name": "T"}).json()["id"]
        booking = call(side, "Anna", "POST", "/transactions", json={
            "account_id": account, "amount": 4, "category_id": categories["GROCERIES"]}).json()["id"]
        file = call(side, "Anna", "POST", f"/transactions/{booking}/attachments",
                    files=upload("a.png", picture())).json()["id"]
        ids[side] = {"account": account, "groceries": categories["GROCERIES"], "tag": tag, "booking": booking,
                     "file": file, "anna": users["Anna"], "lia": users["Lia"],
                     "tim": users["Tim"]}

    setup("py")
    setup("go")

    def show(title, who, method, path, **kw):
        answers = []
        for side in ("py", "go"):
            x = ids[side]
            filled = {k: (json.loads(json.dumps(v) % x) if k == "json" else v) for k, v in kw.items()}
            if "content" in filled:
                filled["content"] = filled["content"] % x
            answers.append(call(side, who, method, path % x, **filled))
        out = [short(r) for r in answers]
        whole = [f"{r.status_code} {r.text}" for r in answers]
        same = UUID.sub("#", whole[0]).rstrip() == UUID.sub("#", whole[1]).rstrip()
        want = EXPECTED.get(title)
        if want is None:
            ok = False
        elif (answers[0].status_code, answers[1].status_code) != want[:2]:
            ok = False
        elif want[2:]:
            ok = all(re.search(pattern, text) for pattern, text in zip(want[2:], whole))
        else:
            ok = want[0] != want[1] or same
        judged.add(title)
        report.append(f"{title}\n    {method} {path} {kw.get('json', kw.get('params', ''))}\n"
                      f"    Python: {out[0]}\n    Go:     {out[1]}   [{'SAME' if same else 'differ'}]")
        if not ok:
            wrong.append(f"[deliberate] {title}: expected {want}, got {out[0]!r} / {out[1]!r}")
            print("DIFF", wrong[-1][:700], flush=True)

    body = {"account_id": "%(account)s", "category_id": "%(groceries)s"}
    show("strict: an amount as text", "Anna", "POST", "/transactions", json={**body, "amount": "5"})
    show("strict: true as an amount", "Anna", "POST", "/transactions", json={**body, "amount": True})
    show("strict: 1 for true", "Anna", "PUT", "/transactions/%(booking)s", json={"receipt_expected": 1})
    show("strict: a booking date as a number", "Anna", "POST", "/transactions", json={**body, "amount": 1, "date": 0})
    show("strict: total=' 1' of payments", "Anna", "GET", "/accounts/%(account)s/payments",
         params={"date": "2026-10-01", "total": " 1"})
    show("strict: a day with a time", "Anna", "POST", "/wishes",
         json={"name": "w", "owner_id": "%(anna)s", "best_checked": "2026-10-01T00:00:00"})
    show("strict: split percentage as text", "Anna", "POST", "/splits",
         json={"name": "s", "shares": {"%(anna)s": "100"}})
    show("whole amounts", "Anna", "GET", "/accounts")
    show("login before the body", None, "POST", "/transactions", content="{",
         headers={"Content-Type": "application/json"})
    show("null changes nothing: users", "Anna", "PUT", "/users/%(lia)s", json={"has_allowance": None})
    show("null changes nothing: category name", "Anna", "PUT", "/categories/%(groceries)s", json={"name": None})
    show("null changes nothing: tag name", "Anna", "PUT", "/tags/%(tag)s", json={"name": None})
    show("null changes nothing: account name", "Anna", "PUT", "/accounts/%(account)s", json={"name": None})
    show("null changes nothing: booking date", "Anna", "PUT", "/transactions/%(booking)s", json={"date": None})
    budget = {}
    for side in ("py", "go"):
        budget[side] = call(side, "Anna", "POST", "/budgets",
                            json={"category_id": ids[side]["groceries"], "limit": 5}).json()["id"]
        ids[side]["budget"] = budget[side]
    show("null changes nothing: budget limit", "Anna", "PUT", "/budgets/%(budget)s", json={"limit": None})
    show("account type null", "Anna", "POST", "/accounts", json={"name": "n", "type": None})
    show("HEAD on a route", "Anna", "HEAD", "/me")
    show("HEAD on a file", "Anna", "HEAD", "/attachments/%(file)s")
    show("malformed Range", "Anna", "GET", "/attachments/%(file)s", headers={"Range": "bytes=abc"})
    show("Range beyond the file", "Anna", "GET", "/attachments/%(file)s", headers={"Range": "bytes=999999-"})
    show("broken form, not logged in", None, "POST", "/attachments", content=b"x",
         headers={"Content-Type": "multipart/form-data"})
    show("broken form, logged in", "Anna", "POST", "/attachments", content=b"garbage",
         headers={"Content-Type": "multipart/form-data; boundary=b"})
    show("slash at the end", "Anna", "GET", "/accounts/")
    show("/docs", None, "GET", "//docs")
    show("/redoc", None, "GET", "//redoc")
    show("malformed cookie", None, "GET", "/me", headers={"Cookie": "a b=c; hub_session=\"tok-Anna"})
    show("unknown method", "Anna", "PATCH", "/tags")
    show("limit beyond 64 bits", "Anna", "GET", "/accounts/%(account)s/transactions",
         params={"limit": str(10**20)})
    show("broken JSON in an import", "Anna", "POST", "/import/preview",
         files=upload("a.json", b'{"transactions": [}'))
    show("number with a huge exponent in a bank file", "Anna", "POST", "/import/preview",
         files=upload("b.csv", bank((IBAN_A, "2026-10-01", "x", "-1.00", "1e2000"))))
    show("price that rounds to 0.00", "Anna", "POST", "/assets", json={
        "name": "n", "price": 0.001, "purchase_date": "2026-01-01", "lifespan_years": 1, "owner_id": "%(anna)s"})
    show("lease ending after 9999", "Anna", "POST", "/assets", json={
        "name": "n", "price": 1, "purchase_date": "9999-01-01", "lifespan_years": 100, "owner_id": "%(anna)s"})
    show("the list of investments afterwards", "Anna", "GET", "/assets")
    show("strict: 5.0 years", "Anna", "POST", "/assets", content=(
        '{"name": "n", "price": 1, "purchase_date": "2026-01-01", "lifespan_years": 5.0, "owner_id": "%(anna)s"}'),
         headers={"Content-Type": "application/json"})
    for side in ("py", "go"):  # Tim (Lia's row is broken in Python by now) leaves the family with a tagged investment that is to be deleted
        ids[side]["kept"] = call(side, "Anna", "POST", "/assets", json={
            "name": "n", "price": 1, "purchase_date": "2026-01-01", "lifespan_years": 1, "owner_id": ids[side]["tim"],
            "tag_ids": [ids[side]["tag"]]}).json()["id"]
    stack.ctl("remove", name="Tim")
    for side in ("py", "go"):
        call(side, "Anna", "GET", "/users")
    show("remove a person, delete their tagged investment", "Anna", "DELETE", "/users/%(tim)s",
         json={"items": [{"kind": "asset", "id": "%(kept)s", "to": "delete"}]})
    mail_ids = []
    for side in ("py", "go"):
        call(side, "Anna", "POST", f"/users/{ids[side]['anna']}/emails", json={"address": "a@example.ch"})
    for title, sender, extra in (
        ("two From headers", "a@example.ch\nFrom: a@example.ch", ""),
        ("unclosed quote then From", '"\nFrom: a@example.ch', ""),
        ("name in gb2312", "=?gb2312?b?xOO6ww==?= <a@example.ch>", ""),
        ("name in utf-7", "=?utf-7?q?Max?= <a@example.ch>", ""),
        ("name in iso-2022-jp", "=?iso-2022-jp?b?GyRCOzMbKEI=?= <a@example.ch>", ""),
        ("an empty From beside the own one", "\nFrom: a@example.ch", ""),
        ("blank inside the address", "a @ example.ch", ""),
        ("a group", "group: a@example.ch;", ""),
    ):
        show(f"receipt mail: {title}", None, "POST", "/inbound",
             content=mail(sender, f"<{len(mail_ids)}{title.replace(' ', '')}@example.ch>"),
             headers={"X-Inbound-Secret": INBOUND})
        mail_ids.append(title)
    for charset in ("x-nope", "utf-7"):
        show(f"a receipt mail as a file, its text in {charset}", "Anna", "POST", "/receipts/read",
             files=upload("m.eml", f"From: a@example.ch\nContent-Type: text/plain; charset={charset}\n\n"
                                   "Total 1.00 CHF\n".encode()))
    # An item_person "" (both answer 500 alike): the spec's list doesn't need it
    show("item person empty text", "Anna", "POST", "/transactions", json={
        "account_id": "%(account)s", "items": [{"name": "x", "amount": 1, "category_id": "%(groceries)s",
                                                "person_id": ""}]})
    for side in ("py", "go"):
        lines = sum(1 for line in stack.logs(side).splitlines() if "/api/v1/me" in line)
        report.append(f"log lines per request, {side}: {lines} for /api/v1/me")
        if bool(lines) != (side == "py"):
            wrong.append(f"[deliberate] log lines per request: {lines} in {side}'s log")
    stack.stop_all()

    # Settings read at the start
    report.append("start with an unknown schema version:")
    for side in ("py", "go"):
        folder = base / f"version-{side}"
        copy_data(base / side, folder)
        con = sqlite3.connect(folder / "budget.db")
        with con:
            con.execute("update alembic_version set version_num='9999'")
        con.close()
        try:
            stack.start(side, folder)
            report.append(f"    {side}: starts")
            wrong.append(f"[deliberate] {side} starts on an unknown schema version")
        except SystemExit as error:
            report.append(f"    {side}: does not start: {str(error)[-200:].strip()}")
            if "9999" not in str(error):
                wrong.append(f"[deliberate] {side} does not start for another reason: {str(error)[-300:]}")
        stack.stop(side)
    wrong += [f"[deliberate] {title}: not shown" for title in EXPECTED if title not in judged]
    return wrong


# --- main -------------------------------------------------------------------------------------------------------------


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("mode", choices=("fakes", "run", "certificate"))
    for name in ("--gateway", "--network", "--prefix", "--tmp", "--python-image", "--go-image"):
        parser.add_argument(name)
    parser.add_argument("--fake-port", type=int)
    parser.add_argument("--proxy-port", type=int)
    parser.add_argument("--only", default="session,swapped,views,crossover,deliberate")
    a = parser.parse_args()
    if a.mode == "certificate":
        return certificate(f"{a.tmp}/fakes")
    if a.mode == "fakes":
        return fakes(a.gateway, a.fake_port, a.proxy_port, f"{a.tmp}/fakes")

    only = set(a.only.split(","))
    stack = Stack(a)
    patterns = message_patterns()
    sessions, crossed, shown, unexpected = [], [], [], []
    routes = []
    try:
        firsts = {}
        for lang in ("de", "en"):
            if only & {"session", "swapped", "views"}:
                print(f"== session {lang}: the same requests against both, on fresh data", flush=True)
                first = run_session(stack, a, lang, patterns)
                firsts[lang] = first
                sessions.append(first)
                routes = first.routes
                print(f"== limits {lang}: AI and mail off, reads used up", flush=True)
                people_again(stack, lang)
                limits(stack, a, lang, first)
            if "swapped" in only:
                print(f"== swapped {lang}: each goes on with the other's data", flush=True)
                sessions.append(run_swapped(stack, a, firsts[lang], lang, patterns))
            if "views" in only:
                print(f"== same data {lang}: every GET for every person", flush=True)
                sessions.extend(run_views(stack, a, lang, patterns))
        if "crossover" in only:
            for order in (("py", "go", "py", "go"), ("go", "py", "go", "py")):
                print(f"== crossover {' -> '.join(order)} on one data folder", flush=True)
                crossover(stack, a, "de", order, patterns, crossed)
        if "deliberate" in only:
            print("== deliberate differences", flush=True)
            unexpected = deliberate(stack, a, shown)
    finally:
        stack.stop_all()

    for line in shown:
        print(line)
    diffs = [d for s in sessions for d in s.diffs] + crossed + unexpected
    print("== summary")
    for s in sessions:
        print(f"  {s.name}: {s.stats['requests']} requests, {s.stats['rows compared']} rows, "
              f"{s.stats['files compared']} files, {s.stats['export files equal']} export files, "
              f"{s.stats['AI requests compared']} AI requests, {len(s.diffs)} difference(s); "
              f"4/4.0: {s.stats['numbers answered as 4 by one and 4.0 by the other']}; export lines accepted for their "
              f"times: {s.stats['export lines accepted: times of creation differ']}")
    if routes:
        met = {key for s in sessions for key in s.met_routes}
        all_routes = {(m, t) for m, t, _ in routes}
        print(f"  routes met: {len(all_routes & met)} of {len(all_routes)}")
        for m, t in sorted(all_routes - met):
            print(f"    not met: {m} {t}")
        keys = sorted({key for key, _, _ in patterns})
        for lang in ("de", "en"):
            missing = [k for k in keys if lang not in {x for s in sessions for x in s.met.get(k, ())}]
            print(f"  messages met in {lang}: {len(keys) - len(missing)} of {len(keys)}; not met: {', '.join(missing)}")
    print(f"  {len(diffs)} difference(s)")
    for d in diffs:
        print("    " + d[:1200])
    sys.exit(3 if diffs else 0)


if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    main()
