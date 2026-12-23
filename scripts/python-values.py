#!/usr/bin/env python3
"""Tables of what the Python backend answers, for the Go backend's tests to compare with (backend-go/internal/*/testdata).

    venv/bin/python scripts/python-values.py             all tables
    venv/bin/python scripts/python-values.py --list      their names
    venv/bin/python scripts/python-values.py NAME ...    only these

CI makes them again and compares (.github/workflows/ci-cd.yml), with the exact Python version named there: patch releases
can read odd input differently, so use that version for a table you commit.

Invented values only, and the same ones on every run (each table seeds its own random numbers).
"""

import base64
import json
import os
import random
import sys
import tempfile
import unicodedata
from contextlib import contextmanager
from datetime import date, datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path
from types import SimpleNamespace

ROOT = Path(__file__).resolve().parents[1]
INTERNAL = ROOT / "backend-go" / "internal"

# Before anything of the app is imported: it must never see a real database or receipt folder
_scratch = tempfile.TemporaryDirectory(prefix="python-values-")
os.environ["DATABASE_URL"] = f"sqlite:///{_scratch.name}/values.db"
os.environ["ATTACHMENTS_DIR"] = f"{_scratch.name}/attachments"
os.environ["DEFAULT_LANGUAGE"] = "de"
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT / "backend"))

from fastapi import HTTPException  # noqa: E402
from fastapi.responses import FileResponse  # noqa: E402
from pydantic import TypeAdapter  # noqa: E402
from python_multipart.multipart import parse_options_header  # noqa: E402
from app import bank_csv, crud, database, emails, emails_api, finance, i18n, messages, models, money, names  # noqa: E402
from app import privacy, reports  # noqa: E402
from app import ask_api, attachments, categories_api, ibans, inbox, receipt_ai, receipt_files, rule_presets  # noqa: E402
from app import schemas  # noqa: E402
from app import spending_ask  # noqa: E402
from app import items as item_rules, month_check, reconcile, users_api  # noqa: E402
from sqlalchemy import create_engine  # noqa: E402
from sqlalchemy.orm import Session  # noqa: E402

TABLES = {}


def table(path):
    """Registers a function as the maker of internal/<path>: it returns {section: [case, ...]}."""

    def register(make):
        TABLES[make.__name__] = (path, make)
        return make

    return register


def write(name):
    path, make = TABLES[name]
    sections = []
    for section, cases in make().items():
        lines = ",\n".join("    " + json.dumps(case, allow_nan=False) for case in cases)
        sections.append(f"  {json.dumps(section)}: [\n{lines}\n  ]")
    target = INTERNAL / path
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_text("{\n" + ",\n".join(sections) + "\n}\n", encoding="utf-8")


def amounts_like(rng, count):
    """Amounts as they occur: whole, to the cent, thirds, halves of a cent, large, negative."""
    makers = [
        lambda: rng.randrange(-100000, 100000) / 100,
        lambda: rng.randrange(-100000, 100000) / 1000,
        lambda: (rng.randrange(-10000, 10000) * 10 + 5) / 1000,
        lambda: rng.randrange(-1000, 1000) / 3,
        lambda: rng.randrange(-50, 50) / 8,
        lambda: float(rng.randrange(-10**6, 10**6)),
        lambda: rng.uniform(-10**7, 10**7),
    ]
    return [rng.choice(makers)() for _ in range(count)]


@table("money/testdata/rounding.json")
def rounding():
    rng = random.Random(1)
    values = [2.675, 0.125, 1.005, 0.375, 2.5, 0.5, 1.5, -2.675, -0.125, -1.005, -2.5, 0.0, -0.0, -0.001, 0.001]
    values += [-0.005, 0.005, 0.015, 0.025, 0.05, 0.15, 0.25, 0.35, -0.05, 1 / 3, -1 / 3, 2 / 3, 100 / 3, 1000 / 12]
    values += [0.1 + 0.2, 84.3, 1234.56, -22.1, 1e15 + 0.5, 123456789.125, 0.285, 1.255, 4.35, 8.875, 1e-9, -1e-9]
    values += amounts_like(rng, 300 - len(values))
    return {
        "cases": [
            {
                "v": v,
                "cents": money.cents(v),
                "round1": round(v, 1),
                "stored": money.Money().process_bind_param(v, None),
                "from": money.Money().process_result_value(money.Money().process_bind_param(v, None), None),
            }
            for v in values
        ]
    }


@table("money/testdata/sums.json")
def sums():
    rng = random.Random(2)
    lists = [[], [-0.0], [-0.0, -0.0], [0.1, 0.2], [0.1] * 10, [1e16, 1.0, -1e16], [1.0, 1e100, 1.0, -1e100]]
    lists += [[1 / 3] * 1000, [0.01] * 1000, [-0.1] * 1000, [1e308, 1e308], [2.675, -2.675]]
    lists += [amounts_like(rng, rng.randrange(1, 12)) for _ in range(60)]
    lists += [amounts_like(rng, 1000) for _ in range(6)]
    cases = []
    for values in lists:
        total = sum(values)
        # An overflow has no JSON number
        if total in (float("inf"), float("-inf")):
            continue
        cases.append({"v": values, "sum": float(total), "cents": money.cents(total)})
    return {"cases": cases}


@table("money/testdata/decimal.json")
def decimals():
    """bank_csv.number (its apostrophes are the caller's in Go, so no case has one: the bank import's tests have them),
    and what bank_csv and migros_csv do with the result."""
    number = bank_csv.number

    rng = random.Random(3)
    texts = ["0", "-0", "-0.00", "1", "-1", "+1", "84.30", "-84.3", ".5", "5.", "1e3", "1E+3", "-1.5e-3", " 12.5 "]
    texts += ["1_000.50", "_1_", "\u00a012\u2003", "\u0661\u0662.\u0663", "\uff11\uff12", "0.125", "0.375", "2.675"]
    texts += ["-0.005", "-0.001", "0.015", "1234567890123456789012345678.9", "9999999999999999999999999999.5"]
    texts += ["99999999999999999999999999995", "0.1234567890123456789012345678901234567890", "1e400", "-1e400"]
    texts += ["1e-400", "0e99999999", "", " ", "abc", "1,5", "1 000", "--1", "1.2.3", "e5", ".", "1e", "0x10"]
    texts += ["NaN", "nan123", "sNaN", "Infinity", "-inf", "\u00bd", "\u00b2", "1\u0000"]
    texts += [f"{v:.{rng.randrange(0, 6)}f}" for v in amounts_like(rng, 60)]
    parsed = []
    for text in texts:
        value = number(text)
        case = {"text": text, "ok": value is not None}
        if value is not None:
            case |= {
                "sign": int(value > 0) - int(value < 0),
                "fixed2": f"{value:.2f}",
                "abs2": f"{abs(value):.2f}",
                "float": repr(float(value)),
                "absfloat": repr(float(abs(value))),
            }
        parsed.append(case)
    pool = [t for t in texts if number(t) is not None and abs(number(t)) < 10**40]
    lists = [["0.1", "0.2"], ["-0", "-0"], ["-0", "0"], ["5", "-5"], ["1e28", "1", "1"], ["1e28", "5"], ["1e28", "15"]]
    lists += [["9999999999999999999999999999", "0.5"], ["1e400", "1", "-1e400"]]
    lists += [[rng.choice(pool) for _ in range(rng.randrange(1, 9))] for _ in range(60)]
    totals = []
    for texts_ in lists:
        # As migros_csv adds: from Decimal(0); "bare" is the plain sum of the values from the first on
        total = Decimal(0)
        bare = number(texts_[0])
        for text in texts_:
            total = total + number(text)
        for text in texts_[1:]:
            bare = bare + number(text)
        totals.append(
            {
                "texts": texts_,
                "fixed2": f"{total:.2f}",
                "float": repr(float(total)),
                "zero": total == 0,
                "bare": f"{bare:.2f}",
                "barefloat": repr(float(bare)),
            }
        )
    return {"parsed": parsed, "sums": totals}


def a_date(rng):
    return date(2020, 1, 1) + timedelta(days=rng.randrange(0, 4000))


def shares_of(rng):
    people = rng.sample(["mum", "dad", "ann", "bob"], rng.randrange(1, 5))
    left, shares = 100, []
    for person in people[:-1]:
        percent = rng.randrange(0, left + 1)
        left -= percent
        shares.append([person, percent])
    shares.append([people[-1], left])
    return shares


@table("finance/testdata/splits.json")
def splits():
    rng = random.Random(4)
    fixed = [[["a", 33], ["b", 33], ["c", 34]], [["a", 70], ["b", 30]], [["a", 100], ["b", 0]], [["b", 50], ["a", 50]]]
    split_cases = []
    for amount in [100.0, 10.0, 0.01, 0.05, -0.01, 2.675, -10.0, 1000.0, 99.99, 0.0, -0.0]:
        split_cases += [{"amount": amount, "shares": shares} for shares in fixed]
    split_cases += [{"amount": amounts_like(rng, 1)[0], "shares": shares_of(rng)} for _ in range(100)]
    for case in split_cases:
        case["result"] = [[k, v] for k, v in finance.split_amount(case["amount"], dict(case["shares"])).items()]
    balance_cases = [
        {"expenses": [], "settlements": [["a", "b", -0.0]]},
        {"expenses": [["a", 0.0, [["a", 50], ["b", 50]]]], "settlements": []},
        {"expenses": [["a", -0.001, [["b", 100]]]], "settlements": []},
        {"expenses": [], "settlements": [["a", "a", 5.0]]},
        # A settled balance is 0, not -0: 0.10 and 0.20 owed, 0.30 settled (only "+ 0.0" makes the sum's -0 a 0)
        {"expenses": [["b", 0.1, [["a", 100]]], ["b", 0.2, [["a", 100]]]], "settlements": [["a", "b", 0.3]]},
    ]
    for _ in range(80):
        expenses = [
            [rng.choice(["mum", "dad", "ann"]), amounts_like(rng, 1)[0], shares_of(rng)]
            for _ in range(rng.randrange(0, 12))
        ]
        settlements = [
            [*rng.sample(["mum", "dad", "ann", "bob"], 2), amounts_like(rng, 1)[0]] for _ in range(rng.randrange(0, 4))
        ]
        balance_cases.append({"expenses": expenses, "settlements": settlements})
    for case in balance_cases:
        result = finance.balances([(p, a, dict(s)) for p, a, s in case["expenses"]], [tuple(s) for s in case["settlements"]])
        case["result"] = [[k, v] for k, v in result.items()]
    return {"split": split_cases, "balances": balance_cases}


@table("finance/testdata/dates.json")
def finance_dates():
    rng = random.Random(5)
    days = [date(2024, 2, 29), date(2023, 1, 31), date(2026, 12, 31), date(2026, 11, 20), date(2027, 1, 1)]
    days += [a_date(rng) for _ in range(40)]
    shifts = []
    for day in days:
        for n in [0, 1, 2, 11, 12, 13, -1, -12, -25, rng.randrange(-60, 120)]:
            shifts.append(
                {
                    "day": str(day),
                    "n": n,
                    "months": str(finance.add_months(day, n)),
                    "years": str(finance.add_years(day, n)),
                }
            )
    dues = []
    for day in days:
        for month in range(1, 13):
            due = finance.next_due(month, day)
            other = a_date(rng)
            dues.append(
                {
                    "today": str(day),
                    "month": month,
                    "next": str(due),
                    "soon": finance.is_due_soon(due, day),
                    "other": str(other),
                    "other_soon": finance.is_due_soon(other, day),
                }
            )
    monthly = [
        {"amount": a, "frequency": f, "result": finance.monthly_equivalent(a, f)}
        for a in [1200.0, 100.0, 55.5, 0.06, 0.18, *amounts_like(rng, 40)]
        for f in ("YEARLY", "MONTHLY")
    ]
    return {"shifts": shifts, "due": dues, "monthly": monthly}


@table("finance/testdata/assets.json")
def assets():
    rng = random.Random(6)
    cases = []
    for i in range(300):
        price = abs(amounts_like(rng, 1)[0])
        bought = a_date(rng)
        lifespan = rng.randrange(1, 21)
        follow = rng.choice([0.0, abs(amounts_like(rng, 1)[0])])
        lease = None
        if i % 2:
            lease = [rng.randrange(1, 200000) / 100, rng.randrange(1, lifespan * 12), rng.choice([0.0, price / 3])]
        # Also on the days that decide: bought today, the lease's end, the replacement
        today = [a_date(rng), bought, finance.add_years(bought, lifespan), bought - timedelta(days=1)][i % 8 // 2]
        if lease and i % 5 == 0:
            today = finance.add_months(bought, lease[1]) - timedelta(days=i % 2 * (i % 3 == 0))
        stats = finance.asset_stats(price, bought, lifespan, follow, today, tuple(lease) if lease else None)
        cases.append(
            {
                "price": price,
                "bought": str(bought),
                "lifespan": lifespan,
                "follow_up": follow,
                "today": str(today),
                "lease": lease,
                "stats": {k: str(v) if isinstance(v, date) else v for k, v in stats.items()},
            }
        )
    return {"cases": cases}


@table("swisstime/testdata/days.json")
def swiss_days():
    rng = random.Random(7)
    instants = []
    for year in (2024, 2026, 2027):
        for month, day, hour in [(3, 28, 22), (3, 28, 23), (3, 29, 1), (10, 24, 22), (10, 25, 1), (10, 31, 23), (12, 31, 23)]:
            instants += [datetime(year, month, day, hour, 30), datetime(year, month, day, hour, 0)]
    instants += [datetime(2000, 1, 1) + timedelta(seconds=rng.randrange(0, 2 * 10**9)) for _ in range(100)]
    starts = [date(2026, 3, 29), date(2026, 3, 30), date(2026, 10, 25), date(2026, 10, 26), date(2026, 1, 1)]
    starts += [a_date(rng) for _ in range(60)]
    return {
        "days": [{"utc": v.isoformat() + "Z", "day": str(reports.swiss_day(v))} for v in instants],
        "starts": [{"day": str(d), "utc": reports.utc_start(d).isoformat() + "Z"} for d in starts],
        "months": [
            {"day": str(d), "back": back, "start": str(reports.month_start(d, back))}
            for d in starts[:20]
            for back in (-13, -1, 0, 1, 2, 5, 11, 12, 25)
        ],
    }


@table("amounts/testdata/amounts.json")
def signs():
    rng = random.Random(8)
    values = [0.0, -0.0, 0.001, -0.001, 2.675, -2.675, 84.3, -84.3, *amounts_like(rng, 40)]
    signed = []
    for value in values:
        for kind in models.CategoryType:
            category = SimpleNamespace(type=kind)
            for refund in (False, True):
                signed.append(
                    {
                        "amount": value,
                        "type": kind.value,
                        "refund": refund,
                        "signed": crud.signed_amount(value, category, refund),
                    }
                )
    refunds = [
        {
            "amount": value,
            "type": kind.value if kind else "",
            "refund": crud.is_refund(value, SimpleNamespace(type=kind) if kind else None),
        }
        for value in values[:12]
        for kind in [*models.CategoryType, None]
    ]
    costs = [{"amount": value, "cost": crud.cost(value)} for value in values]
    times = []
    for text in ["2026-10-31T23:30:00", "2026-10-31T23:30:00+01:00", "2026-01-01T00:00:00+02:00",
                 "2026-07-01T12:00:00-05:30", "2026-07-01T12:00:00+00:00", "2026-07-01T12:00:00.123456+02:00"]:
        value = datetime.fromisoformat(text)
        # A time without a zone is taken as UTC, which the RFC 3339 text for Go then says
        times.append(
            {
                "in": text if value.tzinfo else text + "Z",
                "utc": crud.to_naive_utc(value).strftime("%Y-%m-%d %H:%M:%S.%f"),
            }
        )
    return {"signed": signed, "refunds": refunds, "costs": costs, "times": times}


def code_points():
    return (chr(n) for n in range(sys.maxunicode + 1) if not 0xD800 <= n <= 0xDFFF)


def unassigned():
    """[first, last] of the code points this Python's Unicode version has no character for."""
    ranges = []
    for c in code_points():
        if unicodedata.category(c) == "Cn":
            if ranges and ranges[-1][1] == ord(c) - 1:
                ranges[-1][1] = ord(c)
            else:
                ranges.append([ord(c), ord(c)])
    return ranges


@table("pytext/testdata/casefold.json")
def casefold():
    """Every code point that str.casefold() changes or str.strip() takes away (the others stay as they are)."""
    texts = ["Straße", "STRASSE", "İstanbul", "ẞ", "  Müller  ", "ÄPFEL und Öl", "ﬁn", "ΟΔΟΣ ΟΔΟΣ.", "ǅ", "Ꭰꭰ", "ſ"]
    texts += ["\u001c x \u001f", "\u00a0Zoë\u3000", "\u200bx\u200b", "Å\u212b", "K\u212a"]
    return {
        "texts": [{"in": t, "casefold": t.casefold(), "strip": t.strip(), "key": names.key(t)} for t in texts],
        "folds": [[ord(c), c.casefold()] for c in code_points() if c.casefold() != c],
        "lowers": [[ord(c), c.lower()] for c in code_points() if c.lower() != c],
        "uppers": [[ord(c), c.upper()] for c in code_points() if c.upper() != c],
        "lowered": [{"in": t, "lower": t.lower()} for t in [*texts, "ΟΔΟΣ Σ ΑΣ'Α ΑΣ.", "İİ I\u0307"]],
        "spaces": [ord(c) for c in code_points() if not c.strip()],
        "unassigned": unassigned(),
    }


@table("pytext/testdata/floats.json")
def floats():
    texts = ["1", "0.9", ".5", "5.", "-1", "+1", "0", "1e3", "1E-3", " 0.8 ", "\u00a00.7", "1_000", "1_0.5_0", "_1"]
    texts += ["1_", "1__0", "1._5", "1e1_0", "inf", "-Infinity", "+INF", "nan", "-NaN", "+nan", "infinit", "0x10"]
    texts += ["0x1p-2", "", " ", "abc", "1,5", "1.2.3", "e5", ".", "1e", "1 0", "\u0661.\u0665", "\uff11", "1e400"]
    texts += ["-1e400", "1e-400", "00012", "garbage", "1.0f", "\u00bd", "\u00b2"]
    cases = []
    for text in texts:
        try:
            cases.append({"in": text, "ok": True, "value": repr(float(text))})
        except ValueError:
            cases.append({"in": text, "ok": False})
    return {"cases": cases}


@table("i18n/testdata/languages.json")
def languages():
    headers = ["de-CH,de;q=0.9,en;q=0.8", "en-US,en;q=0.9", "fr-CH, en;q=0.5, de;q=0.7", "fr", "", None]
    headers += ["de;q=garbage, en", "DE", " En-gb ", "en;q=0, de;q=0", "de;q=0.5,en;q=0.5", "en;q=0.5,de;q=0.5"]
    headers += ["de;q=nan, en", "en;q=0.1, de;q=nan", "de;q=nan, en;q=nan", "de;q=inf, en", "de;q=-1, en;q=-2"]
    headers += ["de;q= 0.3 , en;q=0.2", "de ; q=0.1, en;q=0.2", "de;Q=0.1, en;q=0.5", "de;level=1;q=0.1, en;q=0.5"]
    headers += ["de;q=0.1;level=1, en;q=0.05", "de_CH, en;q=0.5", "*, en;q=0.1", ",,de", "de;q=1_0, en;q=2"]
    headers += ["en;q=, de;q=0.1", "de\u00a0, en", "en-, de"]
    return {"headers": [{"header": h, "lang": i18n.from_header(h) or ""} for h in headers]}


@table("i18n/testdata/names.json")
def category_names():
    categories = [SimpleNamespace(name=n["en"], system_key=k, default_key=None) for k, n in i18n.SYSTEM_NAMES.items()]
    categories += [SimpleNamespace(name=n["de"], system_key=None, default_key=k) for k, n in i18n.DEFAULT_NAMES.items()]
    categories += [
        SimpleNamespace(name="Velo", system_key=None, default_key=None),
        SimpleNamespace(name="Essen", system_key=None, default_key="NO_SUCH_KEY"),
        SimpleNamespace(name="Mine", system_key="UNSORTED", default_key="GROCERIES"),
        SimpleNamespace(name="Sport", system_key=None, default_key="SPORT"),
    ]
    cases = []
    for c in categories:
        case = {"name": c.name, "system_key": c.system_key or "", "default_key": c.default_key or ""}
        for lang in i18n.LANGUAGES:
            i18n.set_current(lang)
            case[lang] = i18n.category_name(c)
        case["all"] = sorted(i18n.all_names(c))
        cases.append(case)
    i18n.set_current(None)
    return {"categories": cases}


@table("emails/testdata/addresses.json")
def addresses():
    """An e-mail address as stored (emails.normalize) and whether emails_api takes it."""
    texts = ["  Mum@Example.CH ", "mum@example.ch", "not-an-address", "a@b", "two words@example.ch", "", "@example.ch"]
    texts += ["a@.ch", "a@b.", "a@.", "a@..", "a@b..c", "a@@b.ch", "a@b@c.ch", "a@b.ch\n", "\ta@b.ch\r\n", "a b@c.ch"]
    texts += ["a\u00a0b@c.ch", "a\u001cb@c.ch", "\u001ca@b.ch\u3000", "a@b\u2003.ch", "a@b.c h", "ÄNNE@Müller.CH"]
    texts += ["İ@EXAMPLE.CH", "ΟΔΟΣ@ΟΔΟΣ.GR", "a\u200b@b.ch", ".@..b", "a@b.ch.", "<a@b.ch>"]
    cases = []
    for text in texts:
        address = emails.normalize(text)
        cases.append({"in": text, "address": address, "ok": bool(emails_api.ADDRESS.match(address))})
    return {"cases": cases}


@table("people/testdata/settings.json")
def settings():
    """users.settings as the hub sync leaves it (hub_people._apply), stored as SQLAlchemy's JSON column writes it."""
    before = [
        None,
        {},
        {"language": "de", "theme": "aurora"},
        {"theme": "pastel", "other": 1, "language": "en"},
        {"z": 4.0, "a": [1, 2.5, 1e-05, None, True], "language": "de", "nested": {"b": "Zürich 😀", "a": {}}},
        {"note": 'a "b" \\ c\n', "big": 12345678901234567890, "theme": None},
    ]
    cases = []
    for old in before:
        for language, theme in [("en", "aurora"), ("de", "daely")]:
            new = {**(old or {}), "language": language, "theme": theme}
            stored = json.dumps(old)
            cases.append({"old": stored, "language": language, "theme": theme, "new": json.dumps(new)})
    return {"cases": cases}


@table("privacy/testdata/access.json")
def access():
    """privacy.py for every combination of who asks, whose money it is, and what was shared."""
    models.Base.metadata.create_all(bind=database.engine)
    i18n.set_current("en")
    flags = (True, False)

    def refusal(check, *args):
        try:
            check(*args)
        except HTTPException as error:
            return [error.status_code, error.detail]
        return [200, ""]

    def case(me, target, share, is_self):
        with database.SessionLocal() as db:
            for model in (models.Share, models.Account, models.User):
                db.query(model).delete()
            rows = {"me": me} if is_self else {"me": me, "target": target}
            for key, values in rows.items():
                db.add(models.User(id=key, username=key, role=models.UserRole(values["role"])))
            db.commit()
            # Set afterwards: an insert would put the column's default in the place of a None
            for key, values in rows.items():
                db.query(models.User).filter(models.User.id == key).update(
                    {name: values[name] for name in ("has_allowance", "privacy_enabled", "is_active")}
                )
            whose = "me" if is_self else "target"
            db.add(models.Account(id="account", user_id=whose, name="Bank", type=models.AccountType.BANK))
            db.add(models.Account(id="nobodys", user_id=None, name="Old", type=models.AccountType.BANK))
            if share:
                db.add(models.Share(owner_id=whose, grantee_id="me", level=share))
            if not is_self:
                # The other way round says nothing about what "me" may do
                db.add(models.Share(owner_id="me", grantee_id="target", level="EDIT"))
            db.commit()
            asking = db.query(models.User).filter(models.User.id == "me").one()
            asked = db.query(models.User).filter(models.User.id == whose).one()
            return {
                "me": me,
                "target": target,
                "share": share or "",
                "self": is_self,
                "level": privacy.access_level(db, asking, asked) or "",
                "list": privacy.can_list_user(asking, asked),
                "read_user": refusal(privacy.check_user_access, db, asking, whose),
                "write_user": refusal(privacy.check_user_access, db, asking, whose, True),
                "read_account": refusal(privacy.check_account_access, db, asking, "account"),
                "write_account": refusal(privacy.check_account_access, db, asking, "account", True),
                "read_nobodys": refusal(privacy.check_account_access, db, asking, "nobodys"),
                "missing_user": refusal(privacy.check_user_access, db, asking, "gone"),
                "missing_account": refusal(privacy.check_account_access, db, asking, "gone"),
                "accounts": sorted(a.id for a in privacy.get_accessible_accounts(db, asking)),
                "parents": sorted(u.id for u in privacy.active_parents(db)),
            }

    def person(role, allowance, private, active):
        return {"role": role, "has_allowance": allowance, "privacy_enabled": private, "is_active": active}

    askers = [person("PARENT", True, False, True), person("CHILD", True, False, True)]
    askers += [person("CHILD", False, False, True), person("PARENT", False, True, True)]
    targets = [
        person(role, allowance, private, active)
        for role in ("PARENT", "CHILD")
        for allowance in flags
        for private in flags
        for active in flags
    ]
    # Rows with NULL columns, as an old database may have them
    targets += [person("CHILD", None, False, True), person("CHILD", True, None, True), person("CHILD", True, False, None)]
    targets += [person("PARENT", True, False, None)]
    cases = [case(me, target, share, False) for me in askers for target in targets for share in (None, "NONE", "VIEW", "EDIT")]
    cases += [case(me, me, share, True) for me in askers for share in (None, "NONE")]
    i18n.set_current(None)
    return {"cases": cases}


# What the messages' placeholders are filled with: every name the catalog uses
SAMPLES = {
    "amount": "84,30",
    "count": 7,
    "date": date(2026, 3, 9),
    "direction": "sideways",
    "error": "Expecting value {x}",
    "field": "description",
    "iban": "CH93 0076 2011 6238 5295 7",
    "line": 12,
    "list": "1 budget and 2 tags",
    "month": "März 2026",
    "name": "Zoë {name} <&>",
    "owner": "Ann",
    "target": "Bob",
    "used": "Used by 1 budget",
}


@table("seed/testdata/fresh.json")
def fresh():
    """What rule_presets.seed_new_database puts into an empty database, in both languages (ids and times aside)."""
    cases = {}
    for lang in ("de", "en"):
        os.environ["DEFAULT_LANGUAGE"] = lang
        models.Base.metadata.drop_all(bind=database.engine)
        models.Base.metadata.create_all(bind=database.engine)
        with database.SessionLocal() as db:
            rule_presets.seed_new_database(db)
        with database.engine.connect() as conn:
            columns = "name, type, icon, is_global, system_key, default_key"
            found = conn.exec_driver_sql(f"SELECT {columns} FROM categories").mappings().all()
            cases[f"categories_{lang}"] = [dict(row) for row in found]
            found = conn.exec_driver_sql(
                "SELECT r.text, c.name AS category, r.receipt_expected FROM import_rules r "
                "JOIN categories c ON c.id = r.category_id ORDER BY r.created_at, r.id"
            )
            cases[f"rules_{lang}"] = [dict(row) for row in found.mappings().all()]
    os.environ["DEFAULT_LANGUAGE"] = "de"
    return cases


@table("ibans/testdata/ibans.json")
def iban_values():
    """ibans.compact and ibans.is_valid. All IBANs are invented: random digits with their check digits computed."""
    rng = random.Random(14)
    letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"

    def invented():
        country = "".join(rng.choice(letters) for _ in range(2))
        body = "".join(rng.choice("0123456789" * 3 + letters) for _ in range(rng.choice([11, 12, 17, 24, 30])))
        number = int("".join(str(int(c, 36)) for c in body + country + "00"))
        return f"{country}{98 - number % 97:02d}{body}"

    texts = ["", "   ", "CH93", "9300762011623852957", "CH9300762011623852957", "ch93 0076 2011 6238 5295 7"]
    texts += ["CH93 0076 2011 6238 5295 8", "CH93 0076 2011 6238 5295 7!", "CH00 1234"]
    good = [invented() for _ in range(40)]
    texts += good
    texts += [iban[:-1] + rng.choice("0123456789") for iban in good]
    texts += [" ".join(iban[i : i + 4] for i in range(0, len(iban), 4)).lower() for iban in good[:10]]
    # Lengths around the limits, other spaces, and what upper() and \d make of other letters and digits
    texts += [iban[:14] for iban in good[:3]] + [good[0] + "0" * 30]
    texts += [c.join(["CH93", "00762011623852957"]) for c in "\t\n\u00a0\u001c\u001f\u2003\u3000\u200b"]
    texts += ["CH\u0669\u06630076201162385295\u0667", "CH\uff19\uff1300762011623852957"]
    texts += ["CH9300762011623852957".replace("9", "\u0669", 1), "ß300762011623852957", "ﬀ9300762011623852957"]
    texts += ["CH930076201162385295ſ", "CH930076201162385295ı", "İH9300762011623852957"]
    return {"cases": [{"in": t, "compact": ibans.compact(t), "valid": ibans.is_valid(t)} for t in texts]}


@table("api/testdata/names.json")
def names_stripped():
    """What schemas.CategoryName strips from a name's ends (pydantic's whitespace, not str.strip's), and its limits."""
    adapter = TypeAdapter(schemas.CategoryName)

    def valid(text):
        try:
            return adapter.validate_python(text)
        except ValueError:
            return None

    stripped = [ord(c) for c in code_points() if valid(c + "a" + c) == "a"]
    texts = ["", " ", "  Garten ", "x" * 50, "x" * 51, " " + "x" * 50 + " ", "ä" * 50, "😀" * 50, "😀" * 51, "\u001c"]
    return {"stripped": stripped, "names": [{"in": t, "out": valid(t)} for t in texts]}


@table("api/testdata/used_by.json")
def used_by():
    """categories_api.describe: "Used by ..." of the counts, in both languages."""
    rng = random.Random(15)
    fields = [field for field, _ in categories_api.USERS]
    counts = [{field: 1} for field in fields] + [{field: 2} for field in fields]
    counts += [{field: rng.choice([0, 0, 1, 2, 17]) for field in fields} for _ in range(20)]
    cases = []
    for lang in i18n.LANGUAGES:
        i18n.set_current(lang)
        for count in counts:
            if any(count.values()):
                full = {field: count.get(field, 0) for field in fields}
                cases.append({"lang": lang, "counts": full, "text": categories_api.describe(full)})
    i18n.set_current(None)
    return {"cases": cases}


@table("messages/testdata/messages.json")
def catalog():
    texts, filled, plurals = [], [], []
    for lang in i18n.LANGUAGES:
        i18n.set_current(lang)
        for key, message in messages.MESSAGES[lang].items():
            texts.append({"lang": lang, "key": key, "text": message})
            # A sample missing is a KeyError here, never a silent gap
            filled.append({"lang": lang, "key": key, "text": messages.text(key, **SAMPLES)})
            if key.endswith("_one"):
                stem = key.removesuffix("_one")
                rest = {k: v for k, v in SAMPLES.items() if k != "count"}
                plurals += [
                    {"lang": lang, "key": stem, "n": n, "text": messages.plural(stem, n, **rest)} for n in (0, 1, 2)
                ]
    i18n.set_current(None)
    args = [{"name": k, "int": v} if isinstance(v, int) else {"name": k, "text": str(v)} for k, v in SAMPLES.items()]
    return {"args": args, "catalog": texts, "filled": filled, "plurals": plurals}


@table("attachments/testdata/detect.json")
def detect():
    """attachments.detect of a file's first bytes and name, and the name as attachments.store keeps it."""
    heads = [b"", b"\xff\xd8\xff\xe0 jpeg", b"\xff\xd8", b"\x89PNG\r\n\x1a\n...", b"\x89PNG\n", b"%PDF-1.7\n", b" %PDF-"]
    heads += [b"GIF89a", b"hello", b"PK\x03\x04", b"RIFF....WEBP"]
    mails = [b"From: a@example.ch\r\n\r\nx", b"Subject: Quittung\n\n", b"subject:x", b"FROM: a", b"From:\n\n", b"Subject:   \r\n"]
    mails += [b"From:\n a@example.ch\n", b"From: \n \t\n", b"From:\r x\r", b"From:\r\rSubject: y", b"From:\nSubject: y\n"]
    mails += [b"From:\nFrom: a\n", b"To: a@example.ch\n\nFrom: b", b"body\nFrom: a", b"\nSubject: x", b"X-A: 1\nSubject: x"]
    mails += [b"X A: 1\nSubject: x", b"Subject : x", b"From a@example.ch Mon\n", b"From a@example.ch\nSubject: x\n"]
    mails += [b"X: 1\nFrom a\nSubject: x\n", b"X: 1\nFrom a\n", b": x\nSubject: y", b": x\n y\n", b" x\nSubject: y"]
    mails += [b"\xef\xbb\xbfFrom: a", b"From: \xe4\n", b"Subject:\x0c\n", b"Subject:\x00", b"Fr\xf6m: a", b"From:\x0b"]
    mails += [b"To: x\n Subject: y\n", b"MIME-Version: 1.0\nContent-Type: text/html\nSubject: x\n\n<p>"]
    mails += [b"Subject:\nFrom a\n x\nTo: y\n", b"Subject:\n: x\n y\n"]
    cases = []
    names = ["beleg.eml", "BELEG.EML", "x.EmL", "beleg.txt", "eml", ".eml", "a.eml "]
    for data, filename in [(h, "beleg.eml") for h in heads] + [(h, "beleg.jpg") for h in heads] + [
        (m, "beleg.eml") for m in mails
    ] + [(mails[0], name) for name in names]:
        cases.append((data, filename))
    stored = ["", "a/b.png", "a/", "/", "..", "a\\b.pdf", "x" * 205, "d/" + "ä" * 201, "😀" * 201, "a\nb"]
    cases += [(b"%PDF-", name) for name in stored]
    return {
        "cases": [
            {
                "data": base64.b64encode(data).decode(),
                "filename": filename,
                "type": attachments.detect(data, filename),
                "stored": os.path.basename(filename or "beleg")[:200],
            }
            for data, filename in cases
        ]
    }


@table("api/testdata/served.json")
def served():
    """The Content-Disposition and the ETag that Starlette's FileResponse sends."""
    texts = ["beleg.png", "", "Zürich %22Beleg%22.pdf", 'a "b".pdf', "a b", "a+b&c=d;e,f.pdf", "x'y(1).pdf", "a\\b"]
    texts += ["100%.pdf", "a_b-1.2~.eml", "März.eml", "😀.png", "a\tb", "a#b?.png", "a:b@c!.png", "a*b$.png"]
    dispositions = []
    for name in texts:
        for kind in ("inline", "attachment"):
            response = FileResponse("x", media_type="image/png", filename=name, content_disposition_type=kind)
            dispositions.append({"name": name, "type": kind, "header": response.headers["content-disposition"]})
    rng = random.Random(16)
    etags = []
    times = [(0, 0), (1, 1), (1790000000, 0), (1790000000, 500000000), (1790000000, 999999999)]
    times += [(rng.randrange(1, 2 * 10**9), rng.randrange(0, 10**9)) for _ in range(30)]
    for seconds, nanos in times:
        size = rng.randrange(0, 10**7)
        response = FileResponse("x")
        # st_mtime as os.stat makes it
        stat = SimpleNamespace(st_size=size, st_mtime=seconds + nanos * 1e-9)
        response.set_stat_headers(stat)
        etags.append({"seconds": seconds, "nanos": nanos, "size": size, "etag": response.headers["etag"]})
    return {"dispositions": dispositions, "etags": etags}


@table("api/testdata/form_headers.json")
def form_headers():
    """A form part's Content-Disposition as python-multipart and Starlette read it: the name and the file's name."""
    texts = ['form-data; name="file"; filename="a.pdf"', 'form-data; name="file"', "form-data", "form-data;",
             'form-data; name=file; filename=a b.pdf', 'FORM-DATA; NAME="file"; FileName="A.pdf"',
             'form-data; filename="a;b.pdf"; name="file"', 'form-data; name="file"; filename="a\\"b.pdf"',
             'form-data; name="file"; filename="a\\\\b.pdf"', 'form-data; name="file"; filename=""',
             "form-data; name=\"file\"; filename*=utf-8''a.pdf", 'form-data; name="file"; filename="%22.pdf"',
             'form-data; name="file"; filename="C:\\t\\z.pdf"', 'form-data; name="file"; filename="\\\\h\\s\\z.pdf"',
             'form-data; name="file"; filename="Zürich.pdf"', 'form-data ; name = "file" ; filename = "a.pdf" ',
             'form-data; name="a"; name="file"', 'form-data; name="file"; filename="a.pdf', 'form-data; name="file";; filename=x',
             'form-data; name="file"; filename="a" b"; x=1', 'form-data; name; filename']
    raws = [t.encode("utf-8") for t in texts] + [b'form-data; name="file"; filename="\xe4.pdf"']
    cases = []
    for raw in raws:
        _, options = parse_options_header(raw.decode("latin-1"))

        def decoded(value):
            if value is None:
                return None
            try:
                return value.decode("utf-8")
            except UnicodeDecodeError:
                return value.decode("latin-1")

        cases.append(
            {
                "header": base64.b64encode(raw).decode(),
                "name": decoded(options.get(b"name")),
                "filename": decoded(options.get(b"filename")),
            }
        )
    return {"cases": cases}


@table("draft/testdata/drafts.json")
def drafts():
    """receipt_ai.parse's draft as it is stored, and floats as json.dumps writes them."""
    categories, tags = {"groceries": "c1", "clothing": "c2"}, {"velo": "t1", "sport": "t2"}
    answers = [
        {"shop": "Migros", "date": "2026-10-20", "total": 83.40,
         "items": [{"name": "Brot", "amount": 3.5, "category": "Groceries", "tags": ["Velo", "velo", "Sport"]},
                   {"name": "Hose", "amount": "79,90", "category": "nope"}]},
        {"total": 4, "items": [{"name": "Brot", "amount": 4}]},
        {"shop": "Zürich", "total": 0, "items": [{"amount": 0}, {"amount": None}, {"amount": "-0.001"}]},
        {"total": None, "items": [{"amount": 1}]},
        {},
        {"total": -0.001, "items": []},
        {"total": "CHF 1'234.50", "items": [{"name": "x", "amount": -2}]},
        {"total": 0.0, "items": [{"amount": 0.0}]},
    ]
    found = [{"stored": json.dumps(receipt_ai.parse(json.dumps(a), categories, tags, "u"))} for a in answers]
    rng = random.Random(17)
    values = [0.0, -0.0, 4.0, 3.5, 83.4, -2.0, 0.01, 1e-05, 1e16, 123456789.12, *amounts_like(rng, 20)]
    return {"drafts": found, "numbers": [{"in": v, "text": json.dumps(v)} for v in values]}


# From headers, each a mail of its own. Those the Go backend reads more strictly are named in its test.
FROM_HEADERS = [
    "mum@example.ch", "<mum@example.ch>", "Mum <MUM@Example.ch>", "  Mum   <mum@example.ch>  ", '"Mum" <mum@example.ch>',
    '"Muster, Max" <a@example.ch>', "Muster, Max <a@example.ch>", "a@example.ch, c@example.ch", "a@example.ch,",
    ",a@example.ch", "Max M. Muster <a@example.ch>", "Dr. med. Muster <a@example.ch>", "(privat) a@example.ch (Max)",
    "a@example.ch (Max, Muster)", "Zo\u00eb Beispiel <a@example.ch>", "O'Neil <a@example.ch>", "Max | Shop <a@example.ch>",
    "=?utf-8?q?Muster,_Max?= <a@example.ch>", "=?utf-8?b?TWF4IE11c3Rlcg==?= <a@example.ch>",
    "=?x-unknown?q?M=FC?= <a@example.ch>", "=?utf-8?q?=3Cevil=40x.ch=3E?= <a@example.ch>",
    '"=?utf-8?q?Max?=" <a@example.ch>', '"evil@x.ch" <a@example.ch>', '"a \\" <evil@x.ch>" <a@example.ch>',
    "Max <a@example.ch>\n (folded)", "Max\n <a@example.ch>", "a+x@example.ch", "a..b@example.ch",
    "\u00e4@b\u00fccher.ch", "A.B@Example.CH", "", "x", "undisclosed-recipients:;", "Max <>",
    # Read more strictly by Go
    "a@example.ch <c@example.ch>", "Max <a@example.ch> <c@example.ch>", "<a@example.ch> x", "Max@Muster <a@example.ch>",
    "Max @ Shop <a@example.ch>", "group: a@example.ch;", "a@example.ch;", "a@example.ch>", "<a@example.ch",
    "a@example.ch\\", "Name: <a@example.ch>", "a @ example.ch", '"a b"@example.ch', "a@[1.2.3.4]",
    "Max [Privat] <a@example.ch>", "=?utf-8?b?YUBiLmNo?=, a@example.ch", '"x@evil.ch", a@example.ch',
    "=?utf-8?q?=3E <a@example.ch>",
    # The address as the name: the same one, another case, another one, two of them
    "max@example.ch <max@example.ch>", "Max@Example.CH <max@example.ch>", "max@example.ch <MAX@EXAMPLE.CH>",
    "a@evil.ch <max@example.ch>", "max@example.ch <max@example.ch>, dad@example.ch",
    "max@example.ch, max@example.ch <max@example.ch>", "max@example.ch max@example.ch <max@example.ch>",
    # An encoded word beside a comma
    "=?utf-8?q?M=C3=BCller?=, Max <a@example.ch>", "Max, =?utf-8?q?M=C3=BCller?= <a@example.ch>",
    "=?iso-8859-1?q?M=FCller?= , Max <a@example.ch>", "=?utf-8?q?c=40evil.ch?=, Max <a@example.ch>",
    "=?utf-8?q?=22?=, Max <a@example.ch>", "=?utf-7?q?c+AEA-evil.ch?=, Max <a@example.ch>",
    # An encoded word Python may stumble over, before the address, in a comment and in quotes
    "=?utf-8?q?=0A?= <a@example.ch>", "Max (=?utf-8?q?=0A?=) <a@example.ch>", '"=?utf-8?q?=0A?=" <a@example.ch>',
    "=?utf-7?q?+AAo-?= <a@example.ch>", "=?utf-16?q?=00@?= <a@example.ch>", "=?iso-2022-jp?q?=1B$B?= <a@example.ch>",
    "=?koi8-r?q?=ED=C1=CB=D3?= <a@example.ch>", '"=?utf-8?q?=40?=", a@example.ch', "=?utf-8?b?=2E?= <a@example.ch>",
    # Read by neither
    "a@example.ch.", "a@.example.ch", "a@example..ch",
]

SUBJECTS = [
    "WG: Ihre Bestellung", "=?utf-8?q?Z=C3=BCrich?= =?utf-8?q?_und?=", "=?utf-8?b?UmVjaG51bmc=?= Nr. 5",
    "=?iso-8859-1?q?Gr=FC=DFe?=", "=?x-unknown?q?Gr=FC?= end", "=?utf-8?q?bad=FF?=", "a=?utf-8?q?x?=b",
    "(=?utf-8?q?x?=)", "Z\u00fcrich roh", "=?utf-8?q?a?=  b   =?utf-8?q?c?=", "a\n  folded\n\tmore", "", "   ",
    "x" * 400, "\u00e4" * 400, "=?utf-8?q?a b?=", "=?UTF-8*de?q?x?=", "\ufffd x", "=?utf-8?q?x?==?utf-8?q?y?=",
    "=?cp850?q?=81?=", "=?unknown-8bit?q?=C3=BC?=", "=??q?x?=", "=?utf-8?x?abc?=", "=?utf-8?q?=C3?=",
    "=?windows-1252?q?=80_5.-?=", "=?us-ascii?q?=C3=BC?=", "?= =? =?utf-8?q? a", "=?utf-8?q?a?= ",
    # A letter split over two words, and over a word and what follows it
    "=?utf-8?q?=C3?= =?utf-8?q?=BC?=", "=?utf-8?b?ww==?= =?utf-8?b?vA==?=", "=?utf-8?q?=E2=82?= =?utf-8?q?=AC?= 5",
    "=?utf-8?q?=C3?= x =?utf-8?q?=BC?=", "=?us-ascii?q?=C3?= =?utf-8?q?=BC?=", "=?x-unknown?q?=C3?= =?utf-8?q?=BC?=",
    "=?iso-8859-1?q?=C3?= =?utf-8?q?=BC?=",
]

DATES = [
    "Thu, 22 Oct 2026 18:30:00 +0200", "22 Oct 2026 18:30 -0000", "Thu,22 Oct 26 18.30.00 GMT", "not a date",
    "31 Feb 2026 10:00 +0100", "22 Oct 2026 18:30:00 +9999", "22-Oct-2026 18:30:00 +0100", "Thu Oct 22 18:30:00 2026",
    "22 October 2026 18:30:00 CEST", "22 Oct 2026 18:30:00 (CEST)", "Do, 22 Okt 2026 18:30:00 +0200",
    "22 Oct 2026 24:00:00 +0200", "1 Jan 0001 00:00 +0100", "22 Oct 2026 18:30:00", "Oct 22 2026 18:30:00 EDT",
    "22 Oct 99 18:30:00 -0500", "Thursday, 22-Oct-26 18:30:00 GMT", "22 Oct 2026", "", "1 Jan 2026 0:0 +0560",
]

# The first three took a stranger for Max
ODD_LINES = [
    'From: "a@evil.ch\n:\n " <max@example.ch>\n\n', 'From: "a@evil.ch\nFrom x\n " <max@example.ch>\n\n',
    "From:\n:\n <max@example.ch>\n\n", "From: a@evil.ch\n:x\n\t<max@example.ch>\n\n",
    "From: max@example.ch\n:\n , a@evil.ch\n\n", "From: max@example.ch\nFrom x\n , a@evil.ch\n\n",
    "From: max@example.ch\n: x\n:\n\t.evil.ch\nSubject: s\n\n", "Subject: a\n:\n b\nFrom: max@example.ch\n\n",
    "\nFrom: max@example.ch\n\n", " \nFrom: max@example.ch\n\n", "From x\n <a@evil.ch>\nFrom: max@example.ch\n\n",
    "From:\n\t<max@example.ch>\n\n", "From: Max\n\t <max@example.ch>\n\n", "From: max@example\n\t.ch\n\n",
    'From: "a@evil.ch\r:\r " <max@example.ch>\r\r', 'From: "a@evil.ch\r\n:\r\n " <max@example.ch>\r\n\r\n',
    "From: max@example.ch\r , a@evil.ch\r\r", "From: max@example.ch\rFrom: a@evil.ch\r\r",
    "From: max@example.ch\nSubject: s\nFrom: a@evil.ch\n\n", "From: max@example.ch\n\nFrom: a@evil.ch\n",
    "From : a@evil.ch\n <x>\nFrom: max@example.ch\n\n", "From: max@example.ch\nFrom x\n\n",
    "Subject: s\nFrom x\nFrom: max@example.ch\n\n",
    "Content-Type: message/rfc822\n\nFrom: max@example.ch\n\n",
    "From: a@evil.ch\nContent-Type: multipart/mixed; boundary=B\n\n--B\nFrom: max@example.ch\n\nx\n--B--\n",
    "Content-Type: message/rfc822\nFrom x\nContent-Disposition: attachment; filename=a.eml\n\nSubject: s\n\n",
    # Several From headers, one of them empty or unreadable: Python reads nobody
    "From:\nFrom: max@example.ch\n\n", "From: max@example.ch\nFrom: \n\n", "From:\nfrom:  \nFrom: max@example.ch\n\n",
    "From: max@example.ch\nFrom: undisclosed:;\n\n",
    "From: max@example.ch\nFrom: junk\n\n",
    # Not here: an unclosed quote in an empty From before a second one. Python's patch releases read it differently
    # (inbox/summary_test.go)
]

PART_HEADERS = [
    'Content-Disposition: attachment; filename="a b.pdf"',
    "Content-Disposition: attachment; filename*=utf-8''Quittung%20Z%C3%BCrich.pdf",
    'Content-Disposition: attachment; filename="=?utf-8?q?Z=C3=BC.pdf?="',
    'Content-Disposition: inline; filename*0="abc"; filename*1="def.pdf"', 'Content-Type: application/pdf; name="n.pdf"',
    'Content-Disposition: attachment; filename="Z\u00fc.pdf"', 'Content-Disposition: attachment; filename=""',
    'Content-Type: image/png; name="n.png"\nContent-Disposition: attachment; filename=""',
    'Content-Disposition: attachment; filename="  x.pdf  "',
    'Content-Disposition: attachment; filename="=?utf-8?q?a?= =?utf-8?q?b?="',
    'Content-Disposition: attachment; filename="x/../y.pdf"',
    'Content-Disposition: attachment; filename="' + "l" * 300 + '.pdf"',
]


def nested_mail():
    """A forwarded mail with a mail inside it, both with attachments."""
    inner = (
        "Content-Type: message/rfc822\nContent-Disposition: attachment; filename=\"alt.eml\"\n\n"
        "From: shop@example.ch\nSubject: innen\nContent-Type: multipart/mixed; boundary=C\n\n"
        "--C\nContent-Type: application/pdf; name=innen.pdf\n\nx\n--C--\n"
    )
    related = (
        "Content-Type: multipart/related; boundary=D\n\n"
        "--D\nContent-Type: text/html\n\n<p>Hallo</p>\n"
        "--D\nContent-Type: image/png\nContent-Disposition: inline; filename=logo.png\n\nx\n--D--\n"
    )
    return (
        "From: mum@example.ch\nSubject: WG\nContent-Type: multipart/mixed; boundary=B\n\n"
        f"--B\n{inner}\n--B\n{related}\n--B--\n"
    ).encode()


@table("inbox/testdata/summaries.json")
def mail_summaries():
    """inbox.summary of invented mails: what is listed of a mail, and whom it is from."""
    raws = [(f"from {value!r}", f"From: {value}\nSubject: s\n\nbody\n".encode()) for value in FROM_HEADERS]
    raws += [(f"subject {v!r}", f"From: a@example.ch\nSubject: {v}\n\n".encode()) for v in SUBJECTS]
    raws += [(f"date {v!r}", f"From: a@example.ch\nDate: {v}\n\n".encode()) for v in DATES]
    raws += [
        (f"id {v!r}", f"From: a@example.ch\nMessage-ID: {v}\n\n".encode())
        for v in ["<a@b>", "  <a@b>  ", "a@b", "<a@b> (c)", "=?utf-8?q?x?=", "", "<" + "i" * 400 + "@b>"]
    ]
    raws += [
        (f"part {v!r}", f"From: a@b\nContent-Type: multipart/mixed; boundary=B\n\n--B\n{v}\n\nx\n--B--\n".encode())
        for v in PART_HEADERS
    ]
    raws += [
        ("nested", nested_mail()),
        ("two From headers", b"From: a@example.ch\nFrom: c@example.ch\n\n"),
        ("the same From twice", b"From: a@example.ch\nFrom: a@example.ch\n\n"),
        ("a From with no address beside one", b"From: a@example.ch\nFrom: junk\n\n"),
        ("no From", b"Subject: x\n\n"),
        ("lines ending in CR", b"From: a@example.ch\rSubject: cr\rFrom: c@example.ch\r\rbody"),
        ("lines ending in CR LF", b"From: a@example.ch\r\nSubject: crlf\r\n\r\nbody"),
        ("a header with an umlaut ends them", "Subject: x\nS\u00fcb: y\nFrom: a@example.ch\n\n".encode()),
        ("a line that is no header", b"Subject: x\nbroken line\nFrom: a@example.ch\n\n"),
        ("lines left out", b" continued\nSubject: x\n:foo\nFrom mid\nFrom: a@example.ch\n\n"),
        ("bytes that are no UTF-8", b"From: M\xfcller <a@example.ch>\nSubject: Z\xfcrich \xff\xfe\n\n"),
        ("a message as the body", b"Content-Type: message/rfc822\n\nContent-Disposition: attachment; filename=in.pdf\n\n"),
        ("empty", b""),
        ("an address with a byte that is no UTF-8", b"From: \xffmax@example.ch\n\n"),
        ("an address with a blank of another alphabet", "From: \u0085.max@example.ch\n\n".encode()),
    ]
    raws += [(f"lines {v!r}", v.encode()) for v in ODD_LINES]
    cases = []
    for name, raw in raws:
        found = inbox.summary(raw)
        cases.append(
            {
                "name": name,
                "raw": base64.b64encode(raw).decode(),
                "from": found.from_addrs,
                "subject": found.subject,
                "sent": found.sent_at and found.sent_at.isoformat(),
                "message_id": found.message_id,
                "attachments": found.attachment_names,
            }
        )
    return {"mails": cases}


def empty_session():
    """A database of its own, in memory, with the app's schema."""
    engine = create_engine("sqlite://")
    models.Base.metadata.create_all(engine)
    return Session(engine, autoflush=False)


STORED = "%Y-%m-%d %H:%M:%S.%f"
# Moments around the ends of Swiss days and months, summer and winter time, and equal ones
MOMENTS = [
    "2026-03-28 22:59:59.000000", "2026-03-28 23:00:00.000000", "2026-03-31 21:59:59.999999",
    "2026-03-31 22:00:00.000000", "2026-04-02 12:00:00.000000", "2026-04-02 12:00:00.000000",
    "2026-10-24 22:00:00.000000", "2026-10-31 22:59:59.000000", "2026-10-31 23:00:00.000000",
    "2026-09-01 12:00:00.000000", "2026-09-03 12:00:00.000000", "2026-09-08 12:00:00.000000",
    "2026-08-02 12:00:00.000000", "2026-08-31 12:00:00.000000",
]
DAYS = ["2026-03-29", "2026-04-01", "2026-09-01", "2026-09-02", "2026-09-04", "2026-09-10", "2026-10-31", "2026-11-01"]
SMALL = [-1000, -1001, -999, -900, -1100, -1101, -8430, -8500, -30, -10, -20, 1000, 1001, 2000, 0, -4200]


def ledger(rng, account_type, lines):
    """One account's bookings and bank lines, and what reconcile.py and month_check.py say about them."""
    db = empty_session()
    user = models.User(id="u", username="Muster", role=models.UserRole.PARENT)
    account = models.Account(id="a", user_id="u", name="Bank", type=account_type)
    db.add_all([user, account, models.Category(id="c", name="Essen", type=models.CategoryType.EXPENSE)])
    db.flush()
    bookings, rows = [], []
    for n in range(rng.randrange(3, 22)):
        booking = {
            "id": f"t{n:02d}",
            "amount": rng.choice(SMALL),
            "date": rng.choice(MOMENTS),
            "reference": rng.choice([None, None, "month-check:2026-03", "month-check:2026-09", "x"]),
            "receipt_expected": rng.random() < 0.2,
            "difference": rng.choice([None, None, None, 100, 101, -250, 90, -101]),
            "difference_accepted": rng.random() < 0.3,
            "items": [rng.choice([100, 250, 999, -50])] if rng.random() < 0.15 else [],
            "files": 1 if rng.random() < 0.15 else 0,
        }
        bookings.append(booking)
        t = models.Transaction(
            id=booking["id"], account_id="a", category_id="c", amount=booking["amount"] / 100,
            date=datetime.strptime(booking["date"], STORED), reference=booking["reference"],
            receipt_expected=booking["receipt_expected"], difference_accepted=booking["difference_accepted"],
            difference=None if booking["difference"] is None else booking["difference"] / 100,
        )
        db.add(t)
        for i, cents in enumerate(booking["items"]):
            db.add(models.TransactionItem(transaction_id=t.id, position=i, name="x", amount=cents / 100, category_id="c"))
        for i in range(booking["files"]):
            db.add(models.Attachment(id=f"f{n}-{i}", transaction_id=t.id, filename="f", content_type="x", size=1, sha256="0"))
    db.flush()
    for n in range(lines):
        booking = rng.choice([None, *bookings, *bookings])
        row = {
            "id": f"r{n:02d}",
            "transaction": booking and booking["id"],
            # Mostly the booking's own amount, or a part of it
            "amount": rng.choice([booking["amount"]] * 3 + [booking["amount"] // 2, booking["amount"] - 50])
            if booking
            else rng.choice(SMALL),
            "booked_on": rng.choice(DAYS),
        }
        rows.append(row)
        db.add(models.BankRow(
            id=row["id"], account_id="a", transaction_id=row["transaction"], amount=row["amount"] / 100,
            booked_on=date.fromisoformat(row["booked_on"]), text="x", reference=row["id"],
        ))
    db.commit()

    def ids(found):
        return [t.id for t in found]

    page = crud.get_transactions(db, "a", skip=0, limit=None)
    case = {
        "type": account_type.value,
        "bookings": bookings,
        "rows": rows,
        "page": ids(page),
        "page_2_3": ids(crud.get_transactions(db, "a", skip=2, limit=3)),
        "states": {t.id: [t.state, reconcile.is_open(t.state)] for t in reconcile.annotate(db, page)},
        "summary": reconcile.summary(db, account),
        "months": sorted(month_check.months(db, account).values(), key=lambda m: m["month"]),
        "candidates": [],
        "payments": [],
    }
    for _ in range(8):
        day, amount = rng.choice(DAYS + [None]), rng.choice(SMALL) / 100
        exclude = rng.sample(ids(page), rng.choice([0, 0, 2]))
        found = reconcile.candidates_for_line(db, account, day and date.fromisoformat(day), amount, set(exclude))
        case["candidates"].append({"day": day, "amount": amount, "exclude": exclude, "ids": ids(found)})
    for _ in range(8):
        day, total = rng.choice(DAYS), -rng.choice(SMALL) / 100
        found = reconcile.payments_for_receipt(db, account, date.fromisoformat(day), total)
        case["payments"].append({"day": day, "total": total, "ids": ids(found)})
    db.close()
    return case


def fit_case(rng, items, lines):
    """A booking with these items and bank lines, after reconcile.fit."""
    db = empty_session()
    amount = -sum(items) if items else rng.choice(SMALL)
    t = models.Transaction(id="t", account_id="a", category_id="c", amount=amount / 100, date=datetime(2026, 9, 1))
    t.items = [models.TransactionItem(position=i, name="x", amount=c / 100, category_id="c") for i, c in enumerate(items)]
    t.bank_rows = [
        models.BankRow(account_id="a", amount=c / 100, booked_on=date(2026, 9, 1), text="x", reference=str(i))
        for i, c in enumerate(lines)
    ]
    db.add(t)
    db.flush()
    reconcile.fit(db, t)
    db.flush()
    case = {
        "amount": amount, "items": items, "lines": lines, "fitted": round(t.amount * 100),
        "difference": None if t.difference is None else round(t.difference * 100),
        "added": [[i.position, i.name, round(i.amount * 100), i.category_id] for i in t.items[len(items):]],
    }
    db.close()
    return case


def apply_case(amounts, categories):
    """items.apply: the booking's amount and main category, or the refusal."""
    db = empty_session()
    user = models.User(id="u", username="Muster", role=models.UserRole.PARENT)
    db.add(user)
    for c in sorted(set(categories)):
        db.add(models.Category(id=c, name=c, type=models.CategoryType.EXPENSE))
    db.flush()
    t = models.Transaction()
    lines = [schemas.ItemIn(name="x", amount=a, category_id=c) for a, c in zip(amounts, categories)]
    case = {"amounts": amounts, "categories": categories}
    try:
        item_rules.apply(db, user, t, lines)
        case.update(total=round(t.amount * 100), main=t.category_id, items=[round(i.amount * 100) for i in t.items])
    except HTTPException as error:
        case.update(refused=error.detail)
    db.close()
    return case


@table("reconcile/testdata/ledger.json")
def reconciliation():
    """States, open points, candidates, payments, the month check, fit and the items' total, on invented accounts."""
    rng = random.Random(23)
    types = [models.AccountType.BANK, models.AccountType.SAVINGS, models.AccountType.CLEARING, models.AccountType.CASH]
    ledgers = [ledger(rng, rng.choice(types[:2]), rng.randrange(1, 12)) for _ in range(30)]
    ledgers += [ledger(rng, types[n % 4], 0 if n < 4 else 3) for n in range(8)]
    fits = []
    for _ in range(80):
        items = [rng.choice([5000, 3340, 3430, 8600, 8000, 100, -200, 5, 333]) for _ in range(rng.randrange(0, 4))]
        if items and sum(items) <= 0:
            items = [100]
        lines = [rng.choice([-8430, -8500, -8530, -30, -100, -929, -1029, -1100, 2000, -4215]) for _ in range(rng.randrange(0, 3))]
        fits.append(fit_case(rng, items, lines))
    applies = [
        apply_case([0.1, 0.2, 0.3], ["a", "a", "b"]),
        apply_case([0.3, 0.1, 0.2], ["b", "a", "a"]),
        apply_case([5.0, 5.0], ["b", "a"]),
        apply_case([2.675, 1.005, -0.125], ["a", "b", "c"]),
        apply_case([1.0, -1.0], ["a", "b"]),
        apply_case([0.001, 0.004], ["a", "b"]),
    ]
    for _ in range(60):
        count = rng.randrange(1, 7)
        amounts = [rng.choice([0.1, 0.2, 0.3, 1.005, 2.675, -0.5, 10.0, 0.0, 1 / 3, 79.9, 3.5]) for _ in range(count)]
        applies.append(apply_case(amounts, [rng.choice("abc") for _ in range(count)]))
    return {"ledgers": ledgers, "fits": fits, "items": applies}


@table("api/testdata/datetimes.json")
def datetimes():
    """What pydantic takes for a booking's date, and how it is stored (numbers, its timestamps, are not taken by Go)."""
    texts = [
        "2025-08-03", "2025-08-03T10:00", "2025-08-03 10:00:01", "2025-08-03T10:00:01.1Z",
        "2025-08-03T10:00:01.123456789Z", "2025-08-03t10:00:00z", "2025-08-03_10:00:00", "2025-08-03T10:00:00+0130",
        "2025-08-03T10:00:00+01:00", "2025-01-01T00:30:00+01:00", "2025-08-03T10:00:00-00:00",
        "2025-08-03T10:00:00−01:00", "2025-08-03T10:00:00,5", "2025-08-03T23:59:59.999999-23:59",
        "2025-08-03T10:00:00+01", "2025-08-03T10:00:00 +01:00", "2025-08-03Z", " 2025-08-03", "2025-08-03 ",
        "2025-08-03T24:00:00", "2025-08-03T10", "2025-02-29", "2024-02-29", "0000-01-01", "0001-01-01T00:00:00+01:00",
        "9999-12-31T23:00:00-02:00", "2025-08-03T10:00:60", "2025-08-03T10:60", "2025-08-03T10:00:00+24:00",
        "2025-08-03T10:00:00.Z", "2025-8-3", "2025/08/03", "tomorrow", "", "2025-08-03T10:00:00ZZ",
    ]
    adapter = TypeAdapter(datetime)
    cases = []
    for text in texts:
        try:
            moment = crud.to_naive_utc(adapter.validate_python(text))
            stored = f"{moment.year:04d}" + moment.strftime("-%m-%d %H:%M:%S.%f")
        except (ValueError, OverflowError):
            stored = None
        cases.append({"in": text, "stored": stored})
    return {"cases": cases}


@table("api/testdata/settling.json")
def settling():
    """Balances of amounts that don't divide evenly among three parents, settled as the Common tab proposes (the one
    who owes most pays the one owed most) until nobody is left, and the balances after."""
    cases = []
    for shares, paid in [
        ([33, 33, 34], [(0, 0.01)]),
        ([33, 33, 34], [(1, 33.33)]),
        ([33, 33, 34], [(2, 100.10)]),
        ([33, 33, 34], [(0, 0.01), (1, 33.33), (2, 100.10)]),
        ([34, 33, 33], [(0, 100.10), (0, 100.10), (1, 0.01), (2, 33.33)]),
        ([50, 25, 25], [(1, 0.01), (2, 0.01), (0, 33.33), (1, 100.10)]),
    ]:
        percents = dict(enumerate(shares))
        expenses = [(payer, amount, percents) for payer, amount in paid]
        settlements = []

        def net():
            found = finance.balances(expenses, settlements)
            return [found.get(person, 0.0) for person in range(3)]

        before = net()
        for _ in range(10):
            now = net()
            debtor, creditor = now.index(min(now)), now.index(max(now))
            owed = money.cents(min(-now[debtor], now[creditor]))
            if owed <= 0:
                break
            settlements.append((debtor, creditor, owed))
        cases.append(
            {
                "shares": shares,
                "expenses": [{"payer": payer, "amount": amount} for payer, amount in paid],
                "balances": before,
                "settlements": [{"from": a, "to": b, "amount": amount} for a, b, amount in settlements],
                "after": net(),
            }
        )
    return {"cases": cases}


def removal_setup():
    """An invented family in which dad and kim, both removed in the hub, have something of everything."""
    out = []

    def row(table_name, **values):
        columns = ", ".join(f'"{name}"' for name in values)
        literals = ", ".join(
            "NULL" if v is None else str(v) if isinstance(v, int) else "'" + v.replace("'", "''") + "'"
            for v in values.values()
        )
        out.append(f"INSERT INTO {table_name} ({columns}) VALUES ({literals})")

    day, at = "2026-09-01", "2026-09-01 12:00:00.000000"
    settings = '{"language": "en", "theme": "aurora"}'
    people = [
        ("admin", "Admin", 1, "PARENT", 1, 1),
        ("mum", "mum", 2, "PARENT", 1, 1),
        ("dad", "dad", 3, "PARENT", 1, 0),
        ("kim", "Kim", 4, "CHILD", 0, 0),
    ]
    for person, name, hub_id, role, allowance, active in people:
        row("users", id=person, username=name, hub_id=hub_id, role=role, has_allowance=allowance, privacy_enabled=0,
            is_active=active, settings=settings, failed_logins=0, lockouts=0, wrong_pins=0, token_version=0)
    row("categories", id="food", name="Food", type="EXPENSE", is_global=1)
    row("categories", id="settle", name="Settle up", type="TRANSFER", is_global=1, system_key="SETTLE_UP")
    for tag in ("velo", "garden"):
        row("tags", id=tag, name=tag)
    row("splits", id="half", name="Half", shares='{"dad": 50, "mum": 50}')
    row("splits", id="three", name="Three", shares='{"mum": 50, "dad": 30, "admin": 20}')
    row("splits", id="others", name="Others", shares='{"mum": 50, "admin": 50}')
    row("splits", id="alone", name="Alone", shares='{"dad": 100}')
    for account, owner in [("a-admin", "admin"), ("a-mum", "mum"), ("a-dad", "dad"), ("a-dad2", "dad")]:
        row("accounts", id=account, user_id=owner, name=account, type="BANK")
    for asset, owner, split, kind in [
        ("car", "dad", None, "PURCHASE"),
        ("tv", "dad", None, "LEASE"),
        ("bike", "kim", None, "PURCHASE"),
        ("roof", None, "half", "PURCHASE"),
        ("piano", "mum", None, "PURCHASE"),
    ]:
        row("assets", id=asset, name=asset.title(), price=120000, purchase_date=day, lifespan_years=8, owner_id=owner,
            split_id=split, kind=kind)
    row("asset_tags", asset_id="car", tag_id="velo")
    # No tag on those decided "delete" (tv, bike): Python answers 500 for a tagged one (SQLAlchemy deletes the person before
    # the investment), where Go deletes it as asked (removal_test.go)

    def booking(ident, account, amount, **more):
        values = {"id": ident, "account_id": account, "category_id": "food", "amount": amount, "date": at} | more
        values.setdefault("split_shares", "null")
        row("transactions", **values)

    halves = '{"dad": 50, "mum": 50}'
    booking("t-dad-shared", "a-dad", -1000, split_id="half", split_shares=halves)
    booking("t-dad-receipt", "a-dad", -700)
    booking("t-dad-car", "a-dad2", -500, asset_id="car")
    booking("t-mum-shared", "a-mum", -2000, split_id="half", split_shares=halves)
    booking("t-mum-receipt", "a-mum", -900, split_shares='{"dad": 30, "mum": 70}')
    booking("t-mum-kim", "a-mum", -300, member_id="kim", description="Jacke")
    booking("t-mum-car", "a-mum", -120000, asset_id="car", asset_purchase=1)
    booking("t-mum-tv", "a-mum", -4000, asset_id="tv", asset_purchase=1)
    booking("t-mum-bike", "a-mum", -100, asset_id="bike")
    booking("t-admin", "a-admin", -100, split_id="three", split_shares='{"mum": 50, "dad": 30, "admin": 20}')
    for ident, account, amount in [
        ("s1-out", "a-dad", -5000),
        ("s1-in", "a-mum", 5000),
        ("s2-out", "a-mum", -600),
        ("s2-in", "a-admin", 600),
        ("s3-out", "a-mum", -700),
        ("s3-in", "a-dad", 700),
    ]:
        booking(ident, account, amount, category_id="settle", split_shares=None)
    for ident, sender, receiver, amount in [("s1", "dad", "mum", 5000), ("s2", "mum", "admin", 600),
                                            ("s3", "mum", "dad", 700)]:
        row("settlements", id=ident, from_user_id=sender, to_user_id=receiver, amount=amount, date=at,
            from_transaction_id=f"{ident}-out", to_transaction_id=f"{ident}-in")
    for item, transaction, position, person in [
        ("i1", "t-dad-receipt", 0, "mum"),
        ("i2", "t-dad-receipt", 1, "kim"),
        ("i3", "t-mum-receipt", 0, "dad"),
        ("i4", "t-mum-receipt", 1, "kim"),
        ("i5", "t-mum-receipt", 2, "mum"),
        ("i6", "t-mum-receipt", 3, None),
    ]:
        row("transaction_items", id=item, transaction_id=transaction, position=position, name=item, amount=100,
            category_id="food", person_id=person)
        row("transaction_item_tags", item_id=item, tag_id="velo")
    for ident, transaction, owner in [
        ("f-dad-own", "t-dad-shared", "dad"),
        ("f-dad-by-mum", "t-dad-receipt", "mum"),
        ("f-mum-by-dad", "t-mum-shared", "dad"),
        ("f-settlement", "s1-out", "dad"),
        ("f-pending-dad", None, "dad"),
        ("f-pending-mum", None, "mum"),
        ("f-mum-kim", "t-mum-kim", "kim"),
    ]:
        row("attachments", id=ident, transaction_id=transaction, owner_id=owner, filename="beleg.png",
            content_type="image/png", size=3, sha256=ident, created_at=at)
    row("bank_rows", id="row-linked", account_id="a-mum", transaction_id="t-mum-shared", booked_on=day, text="x",
        amount=-2000, reference="ref-1", imported_at=at)
    row("bank_rows", id="row-open", account_id="a-mum", booked_on=day, text="y", amount=-100, reference="ref-2",
        imported_at=at)
    for ident, person, booked in [("mail-dad", "dad", at), ("mail-mum", "mum", None), ("mail-kim", "kim", None)]:
        row("inbox_mails", id=ident, person_id=person, from_addr="a@example.ch", subject="x", received_at=at,
            message_id=ident, attachment_names="[]", size=3, sha256=ident, booked_at=booked)
    for ident, person, booked in [("photo-dad", "dad", None), ("photo-booked", "dad", at), ("photo-mum", "mum", None)]:
        row("inbox_photos", id=ident, person_id=person, taken_at=at, size=3, sha256=ident, read_state="waiting",
            booked_at=booked)
    for person in ("dad", "kim", "mum"):
        row("receipt_reads", id=f"read-{person}", user_id=person, read_at=at)
        row("user_emails", id=f"mail-of-{person}", user_id=person, address=f"{person}@example.ch")
    for cost, owner, split, frequency in [
        ("phone", "dad", None, "YEARLY"),
        ("club", "kim", None, "YEARLY"),
        ("rent", None, "half", "MONTHLY"),
        ("own", "mum", None, "YEARLY"),
    ]:
        row("planned_costs", id=cost, name=cost.title(), category_id="food", amount=30000, frequency=frequency,
            due_month=3, owner_id=owner, split_id=split)
    for ident, person, category, tag in [
        ("b-dad", "dad", "food", None),
        ("b-dad-tag", "dad", None, "velo"),
        ("b-kim", "kim", "food", None),
        ("b-mum", "mum", "food", None),
    ]:
        row("budgets", id=ident, user_id=person, category_id=category, tag_id=tag, period="MONTHLY", limit=10000)
    for ident, owner, split in [("w-dad", "dad", None), ("w-kim", "kim", None), ("w-half", None, "half"),
                                ("w-mum", "mum", None)]:
        row("wishes", id=ident, name=ident, owner_id=owner, split_id=split, position=1, created_at=at)
    for ident, owner, grantee, level in [
        ("sh1", "dad", "mum", "VIEW"),
        ("sh2", "mum", "dad", "EDIT"),
        ("sh3", "kim", "dad", "NONE"),
        ("sh4", "admin", "mum", "VIEW"),
    ]:
        row("shares", id=ident, owner_id=owner, grantee_id=grantee, level=level)
    row("article_rules", id="rule", name="Brot", name_key="brot", category_id="food", created_at=at)
    row("article_rule_tags", rule_id="rule", tag_id="velo")
    row("article_rule_suggestions", id="suggestion", name="Milch", name_key="milch", category_id="food", created_at=at,
        updated_at=at)
    row("article_rule_suggestion_tags", suggestion_id="suggestion", tag_id="garden")
    row("import_rules", id="import", text="coop", category_id="food", created_at=at, receipt_expected=0)
    return out


@table("api/testdata/removal.json")
def removal():
    """What DELETE /users/{id} leaves in every table (of the schema the Go backend creates), and what it answers."""
    from sqlalchemy.exc import IntegrityError

    schema = (INTERNAL / "db" / "create_0024.sql").read_text(encoding="utf-8")
    setup = removal_setup()

    def decide(*decisions):
        return {"items": [{"kind": kind, "id": ident, "to": to} for kind, ident, to in decisions]}

    good = [("asset", "car", "owner:mum"), ("asset", "tv", "delete"), ("planned", "phone", "split:half")]
    bad = lambda to: decide(*good[:2], ("planned", "phone", to))  # noqa: E731
    cases = [
        {
            "name": "dad, then kim",
            "setup": [],
            "steps": [
                ("admin", None),
                ("mum", None),
                ("nobody", None),
                ("dad", None),
                ("dad", decide(*good[:1])),
                ("dad", bad("owner:dad")),
                ("dad", bad("owner:nobody")),
                ("dad", bad("split:nope")),
                ("dad", bad("delete:")),
                ("dad", bad("")),
                # Items of others are not asked about; the last decision of an item counts
                ("dad", decide(("planned", "phone", "nonsense"), ("asset", "piano", "delete"), *good)),
                ("kim", decide(("asset", "bike", "delete"), ("planned", "club", "owner:mum"))),
                ("kim", None),
            ],
        },
        {
            "name": "imported bank lines stop the removal",
            "setup": [
                "INSERT INTO bank_rows (id, account_id, booked_on, text, amount, reference, imported_at) VALUES "
                "('row-dad', 'a-dad', '2026-09-01', 'z', -100, 'ref-3', '2026-09-01 12:00:00.000000')"
            ],
            "steps": [("dad", decide(*good))],
        },
        {
            "name": "an asset given to a child, a bill to the other removed person",
            "setup": [],
            "steps": [("dad", decide(("asset", "car", "owner:kim"), ("asset", "tv", "split:alone"),
                                     ("planned", "phone", "owner:kim")))],
        },
    ]
    i18n.set_current("en")
    tables = []
    for number, case in enumerate(cases):
        path = Path(_scratch.name) / f"removal-{number}.db"
        path.unlink(missing_ok=True)
        engine = create_engine(f"sqlite:///{path}")
        database.enable_foreign_keys(engine)
        with engine.begin() as connection:
            for statement in schema.split(";\n"):
                if statement.strip() and not statement.strip().startswith("--") or "CREATE" in statement:
                    connection.exec_driver_sql(statement)
            for statement in setup + case["setup"]:
                connection.exec_driver_sql(statement)
            tables = sorted(
                name
                for [name] in connection.exec_driver_sql("SELECT name FROM sqlite_master WHERE type = 'table'")
                if name != "alembic_version"
            )

        def dump():
            found = {}
            with engine.connect() as connection:
                for name in tables:
                    columns = sorted(c[1] for c in connection.exec_driver_sql(f"PRAGMA table_info({name})"))
                    quoted = " || '|' || ".join(f'quote("{column}")' for column in columns)
                    query = f"SELECT {quoted} FROM {name} ORDER BY 1"
                    found[name] = [line for [line] in connection.exec_driver_sql(query)]
            return found

        steps = []
        for person, body in case["steps"]:
            step = {"person": person, "body": body}
            # As the app's sessions (database.py)
            with Session(engine, autoflush=False) as db:
                admin = db.query(models.User).filter(models.User.id == "admin").one()
                try:
                    removed = users_api.delete_user(
                        person, None if body is None else schemas.MemberRemoval(**body), admin, db
                    )
                    step["status"] = 200
                    step["answer"] = schemas.User.model_validate(removed).model_dump(mode="json")
                except HTTPException as error:
                    step["status"] = error.status_code
                    step["answer"] = {"detail": error.detail}
                except IntegrityError:
                    step["status"] = 500
                    step["answer"] = None
            step["tables"] = dump()
            steps.append(step)
        case["steps"] = steps
        engine.dispose()
    i18n.set_current(None)
    return {"setup": setup, "tables": tables, "cases": cases}


# The export's cells and CSV text (export_api.cell, to_csv)
@table("export/testdata/cells.json")
def export_cells():
    from app import export_api

    def typed(value):
        if value is None:
            return ["none", None]
        if isinstance(value, datetime):
            return ["time", value.strftime("%Y-%m-%dT%H:%M:%S")]
        if isinstance(value, date):
            return ["date", value.isoformat()]
        return [type(value).__name__, repr(value) if isinstance(value, float) else value]

    rng = random.Random(81)
    texts = [
        "", "Coop", "=1+1", "+41 Coop", "-5% Rabatt", "@SUM(A1)", "\tTab", "\rReturn", " =1+1", "'=1+1", "a,b", 'say "so"',
        "two\nlines", "cr\rinside", "crlf\r\n", " lead", "trail ", "\\.", "semi;colon", "tab\tinside", "Znüni 🚲", "\x0b",
        "\u2028", "a\x00b", "–5", "−5", "=", '"', ",", "\n",
    ]
    values = [None, True, False, 0, -7, 2026, 84.0, 1e16, 1e-5, -0.0, 0.0, -84.3, 915.7, 100000.0, 1 / 3, 1e22, 31040.0]
    values += amounts_like(rng, 40) + texts
    values += [date(2026, 10, 14), date(9999, 12, 31), date(1, 1, 1), datetime(2026, 10, 14, 9, 30), datetime(5, 1, 1),
               datetime(999, 12, 31, 23, 59, 59)]
    rows = [[rng.choice(texts) for _ in range(rng.choice([1, 2, 3, 6]))] for _ in range(60)]
    rows += [[""], ["", ""], [" "]]
    return {
        "cells": [{"in": typed(v), "out": export_api.cell(v)} for v in values],
        "csv": [{"row": row, "out": export_api.to_csv(["a", "b"], [row])} for row in rows],
    }


VIEW_TODAY = date(2026, 10, 15)


def views_setup():
    """An invented family with something of everything the reports, budgets, wishes, export and inventory views show."""
    rng = random.Random(82)
    out = []

    def row(table_name, **values):
        columns = ", ".join(f'"{name}"' for name in values)
        literals = ", ".join(
            "NULL" if v is None else str(int(v)) if isinstance(v, int) else "'" + v.replace("'", "''") + "'"
            for v in values.values()
        )
        out.append(f"INSERT INTO {table_name} ({columns}) VALUES ({literals})")

    people = [
        ("admin", "Admin", 1, "PARENT", 1, 0, 1, "en"),
        ("mum", "mum", 2, "PARENT", 1, 0, 1, "de"),
        ("dad", "dad", 3, "PARENT", 1, 0, 1, "en"),
        ("teen", "teen", 4, "CHILD", 1, 0, 1, "de"),
        ("kim", "Kim", 5, "CHILD", 0, 0, 1, "en"),
        ("shy", "shy", 6, "CHILD", 1, 1, 1, "en"),
        ("gone", "gone", 7, "PARENT", 1, 0, 0, "en"),
    ]
    for person, name, hub_id, role, allowance, private, active, language in people:
        row("users", id=person, username=name, hub_id=hub_id, role=role, has_allowance=allowance, privacy_enabled=private,
            is_active=active, settings=json.dumps({"language": language, "theme": "aurora"}), failed_logins=0,
            lockouts=0, wrong_pins=0, token_version=0)
    for ident, owner, grantee, level in [
        ("sh1", "mum", "admin", "VIEW"), ("sh2", "admin", "mum", "EDIT"), ("sh3", "teen", "dad", "NONE"),
        ("sh4", "gone", "mum", "EDIT"),
    ]:
        row("shares", id=ident, owner_id=owner, grantee_id=grantee, level=level)
    categories = [
        ("food", "Groceries", "EXPENSE", None, "GROCERIES"), ("clothes", "Clothing", "EXPENSE", None, "CLOTHING"),
        ("own", "=Hobby, \"own\"", "EXPENSE", None, None), ("pay", "Salary", "INCOME", None, "SALARY"),
        ("settle", "Settle up", "TRANSFER", "SETTLE_UP", None), ("unsorted", "Unsorted", "EXPENSE", "UNSORTED", None),
    ]
    for ident, name, kind, system, default in categories:
        row("categories", id=ident, name=name, type=kind, is_global=1, system_key=system, default_key=default)
    tags = [("velo", "Velo", "🚲"), ("sport", "Sport", None), ("garden", "garden", None), ("odd", "=Odd", "@"),
            ("spare", "Äpfel", None)]
    for ident, name, icon in tags:
        row("tags", id=ident, name=name, icon=icon)
    halves = {"mum": 50, "dad": 50}
    thirds = {"mum": 33, "dad": 34, "admin": 33}
    for ident, name, shares in [("half", "Halves", halves), ("third", "Thirds, all", thirds), ("kids", "-Kids", {"kim": 100})]:
        row("splits", id=ident, name=name, shares=json.dumps(shares))
    accounts = [
        ("a-admin", "admin", "Admin bank", "BANK", None), ("a-mum", "mum", "Mum bank", "BANK", "CH9300762011623852957"),
        ("a-mum2", "mum", "+Cash", "CASH", None), ("a-dad", "dad", "Dad bank", "BANK", None),
        ("a-teen", "teen", "Teen", "SAVINGS", None), ("a-shy", "shy", "Shy", "CASH", None),
        ("a-gone", "gone", "Gone", "BANK", None), ("a-empty", "mum", "Empty", "CLEARING", None),
    ]
    for ident, owner, name, kind, iban in accounts:
        row("accounts", id=ident, user_id=owner, name=name, type=kind, iban=iban)
    at = "2026-01-01 12:00:00.000000"
    assets = [
        # id, price, bought, years, owner, split, kind, archived, rate, months, final, tags, notes
        ("car", 2400000, "2022-10-14", 8, None, "half", "PURCHASE", None, None, None, None, ["velo", "sport"], "=note"),
        ("bike", 89900, "2026-07-01", 7, "mum", None, "PURCHASE", None, None, None, None, ["velo"], None),
        ("lease", 500000, "2026-03-01", 10, "dad", None, "LEASE", None, 39000, 48, 1200000, ["garden", "velo"], None),
        ("oldlease", 100000, "2020-01-31", 9, None, "third", "LEASE", None, 25000, 24, 500000, [], None),
        ("sold", 100100, "2024-02-29", 3, None, "third", "PURCHASE", "2026-05-01", None, None, None, ["sport"], None),
        ("planned", 33333, "2027-01-01", 5, "teen", None, "PURCHASE", None, None, None, None, ["odd"], None),
        ("gonething", 5000, "2025-05-05", 2, "gone", None, "PURCHASE", None, None, None, None, ["spare"], None),
        ("admins", 120000, "2025-10-15", 1, "admin", None, "PURCHASE", None, None, None, None, ["sport"], None),
    ]
    for ident, price, bought, years, owner, split, kind, archived, rate, months, final, tagged, notes in assets:
        row("assets", id=ident, name=ident.title(), price=price, purchase_date=bought, lifespan_years=years,
            owner_id=owner, split_id=split, kind=kind, archived_on=archived, lease_rate=rate, lease_months=months,
            lease_final=final, notes=notes)
        for tag in tagged:
            row("asset_tags", asset_id=ident, tag_id=tag)
    moments = [
        "2025-12-31 22:59:59.000000", "2025-12-31 23:00:00.000000", "2026-04-30 22:00:00.000000",
        "2026-07-31 21:59:59.999999", "2026-07-31 22:00:00.000000", "2026-09-30 21:30:00.000000",
        "2026-09-30 22:30:00.000000", "2026-10-02 12:00:00.000000", "2026-10-02 12:00:00.000000",
        "2026-10-15 12:00:00.000000", "2026-10-31 22:59:59.000000", "2026-10-31 23:00:00.000000",
        "2026-12-31 23:00:00.000000", "2027-03-01 12:00:00.000000", "2026-05-15 08:00:00.000000",
    ]
    texts = ["Coop", "=HYPERLINK(1)", "+41 Coop", "-5%", "@SUM", "a,b", 'say "so"', "two\nlines", "Znüni", None, ""]
    items = 0
    for n in range(140):
        account = rng.choice([a for a, *_ in accounts if a != "a-empty"])
        category = rng.choice(["food", "food", "clothes", "own", "pay", "unsorted", "settle"])
        cents = rng.choice([rng.randrange(1, 40000), 1, 5, 333, 1005, 8430])
        sign = 1 if category == "pay" else -1
        if rng.random() < 0.1:
            sign = -sign
        values = dict(id=f"t{n:03d}", account_id=account, category_id=category, amount=sign * cents,
                      date=rng.choice(moments), description=rng.choice(texts), split_shares="null",
                      receipt_expected=0, difference_accepted=0, asset_purchase=0)
        if category != "settle":
            if rng.random() < 0.25:
                split = rng.choice(["half", "third"])
                values |= dict(split_id=split, split_shares=json.dumps({"half": halves, "third": thirds}[split]))
            elif rng.random() < 0.1:
                values |= dict(split_shares=json.dumps(halves))
            if rng.random() < 0.2:
                values |= dict(member_id=rng.choice(["kim", "teen", "mum"]))
            if rng.random() < 0.2:
                values |= dict(asset_id=rng.choice([a[0] for a in assets]))
                values["asset_purchase"] = int(rng.random() < 0.4)
            if rng.random() < 0.1:
                values |= dict(reference=f"ref:{n}")
        row("transactions", **values)
        if category not in ("settle", "pay") and rng.random() < 0.35:
            for position in range(rng.randrange(1, 4)):
                items += 1
                ident = f"i{items:03d}"
                row("transaction_items", id=ident, transaction_id=values["id"], position=position,
                    name=rng.choice(["Brot", "=Milch", "Rabatt", "Hose, blau"]),
                    amount=rng.choice([350, 1005, -200, 79900, rng.randrange(1, 9000)]),
                    category_id=rng.choice(["food", "clothes", "own"]),
                    person_id=rng.choice([None, None, "kim", "mum", "teen", "dad"]))
                for tag in rng.sample(["velo", "sport", "garden", "odd"], rng.choice([0, 0, 1, 2])):
                    row("transaction_item_tags", item_id=ident, tag_id=tag)
    for ident, transaction, name in [("f1", "t000", "beleg.pdf"), ("f2", "t001", "=x.png"), ("f3", "t002", "a.png")]:
        row("attachments", id=ident, transaction_id=transaction, owner_id="mum", filename=name,
            content_type="application/pdf", size=3, sha256=ident, created_at=at)
    for n in range(12):
        account = rng.choice(["a-mum", "a-dad", "a-admin"])
        row("bank_rows", id=f"row{n:02d}", account_id=account, transaction_id=rng.choice([None, f"t{n:03d}"]),
            booked_on=rng.choice(["2026-09-01", "2026-09-05"]),
            valuta_on=rng.choice([None, "2026-09-02"]), text=rng.choice(["-TWINT, Muster", "Muster"]),
            amount=rng.choice([-8430, 100, 5]), balance=rng.choice([None, 91570, -5]), reference=f"bank-{n}",
            imported_at=f"2026-09-30 10:00:00.{(n * 7) % 12:06d}")
    for n, (sender, receiver) in enumerate([("dad", "mum"), ("mum", "admin"), ("gone", "mum")]):
        row("settlements", id=f"s{n}", from_user_id=sender, to_user_id=receiver, amount=1005 * (n + 1),
            date=f"2026-0{9 - n}-01 12:00:00.000000")
    budgets = [
        ("b1", "mum", "food", None, "MONTHLY", 20000), ("b2", "mum", None, "velo", "YEARLY", 400000),
        ("b3", "mum", "clothes", None, "YEARLY", 1), ("b4", "mum", "pay", None, "MONTHLY", 100),
        ("b5", "dad", None, "sport", "MONTHLY", 33333), ("b6", "teen", "food", None, "MONTHLY", 0),
        ("b7", "admin", "own", None, "YEARLY", 99999), ("b8", "shy", "food", None, "MONTHLY", 5000),
        ("b9", "gone", "food", None, "MONTHLY", 5000),
    ]
    for ident, person, category, tag, period, limit in budgets:
        row("budgets", id=ident, user_id=person, category_id=category, tag_id=tag, period=period, limit=limit)
    for n, (owner, split, frequency, due) in enumerate([
        ("mum", None, "YEARLY", 11), ("dad", None, "YEARLY", 1), (None, "half", "MONTHLY", None),
        (None, "third", "YEARLY", 10), ("teen", None, "YEARLY", None), ("shy", None, "YEARLY", 3),
    ]):
        row("planned_costs", id=f"p{n}", name=["Phone", "=Club"][n % 2], category_id="food", amount=1000 + n * 3333,
            frequency=frequency, due_month=due, owner_id=owner, split_id=split, notes=rng.choice([None, "-n"]))
    wish_owners = ["mum", "mum", "mum", "dad", "dad", "teen", "teen", "shy", "admin", "gone", None, None, None, None]
    for n in range(30):
        owner = wish_owners[n % len(wish_owners)]
        planned = owner is None or rng.random() < 0.5
        row("wishes", id=f"w{n:02d}", name=rng.choice(["Bike", "=Sofa", "Lamp, red"]) + f" {n}",
            estimate=rng.choice([None, 0, 12000, 9999]), best_price=rng.choice([None, None, 0, 9950]),
            best_shop=rng.choice([None, "@Shop"]), best_url=rng.choice([None, "https://example.com/a,b"]),
            best_checked=rng.choice([None, "2026-10-01"]), notes=rng.choice([None, "+n", "a\nb"]),
            owner_id=owner, split_id=rng.choice(["half", "third"]) if owner is None else None,
            position=rng.randrange(1, 8), family_position=rng.randrange(1, 9) if planned else None,
            bought_on="2026-09-09" if rng.random() < 0.15 else None, created_at=at)
    for ident, name, category, tagged in [
        ("r1", "straße", "food", ["velo", "sport"]), ("r2", "STRASSE 2", "clothes", []), ("r3", "=Äpfel", "own", ["odd"]),
        ("r4", "apfel", "food", []), ("r5", "Zopf", "unsorted", ["garden"]),
    ]:
        row("article_rules", id=ident, name=name, name_key=name.strip().casefold(), category_id=category, created_at=at)
        for tag in tagged:
            row("article_rule_tags", rule_id=ident, tag_id=tag)
    return out


def views_database(name, setup):
    """A database with the Go backend's schema and the setup's rows."""
    schema = (INTERNAL / "db" / "create_0024.sql").read_text(encoding="utf-8")
    path = Path(_scratch.name) / f"{name}.db"
    path.unlink(missing_ok=True)
    engine = create_engine(f"sqlite:///{path}")
    database.enable_foreign_keys(engine)
    with engine.begin() as connection:
        for statement in schema.split(";\n"):
            if statement.strip() and not statement.strip().startswith("--") or "CREATE" in statement:
                connection.exec_driver_sql(statement)
        for statement in setup:
            connection.exec_driver_sql(statement)
    return engine


@contextmanager
def frozen_today():
    from app import assets, planned_costs

    modules = (reports, assets, planned_costs)
    kept = [m.today for m in modules]
    for module in modules:
        module.today = lambda: VIEW_TODAY
    try:
        yield
    finally:
        for module, today in zip(modules, kept):
            module.today = today


@table("api/testdata/views.json")
def views():
    """What the reports, budgets, wishes, export and inventory views answer each person."""
    from app import budgets_api, export_api, inventory_view, wishes_api

    setup = views_setup()
    engine = views_database("views", setup)
    people = ["admin", "mum", "dad", "teen", "shy"]
    cases = []

    def answered(person, path, make, model=None):
        with Session(engine, autoflush=False) as db:
            user = db.get(models.User, person)
            i18n.set_current(user.language)
            try:
                value = make(db, user)
                if model is not None:
                    value = TypeAdapter(model).dump_python(TypeAdapter(model).validate_python(value), mode="json")
                cases.append({"person": person, "path": path, "status": 200, "answer": value})
            except HTTPException as error:
                cases.append({"person": person, "path": path, "status": error.status_code,
                              "answer": {"detail": error.detail}})

    with frozen_today(), Session(engine) as db:
        transactions = [t for [t] in db.query(models.Transaction.id).order_by(models.Transaction.id)]
        assets = [a for [a] in db.query(models.Asset.id).order_by(models.Asset.id)]
    exports = []
    with frozen_today():
        for person in people:
            for period in ["month", "3months", "year", "all"]:
                answered(person, f"/reports/summary?range={period}",
                         lambda db, user: reports.summary(db, user, period, VIEW_TODAY))
            for other in ["admin", "mum", "dad", "teen", "kim", "shy", "gone", "nobody"]:
                answered(person, f"/reports/summary?user_id={other}&range=year",
                         lambda db, user: reports.summary(
                             db, privacy.check_user_access(db, user, other), "year", VIEW_TODAY))
                answered(person, f"/budgets?user_id={other}",
                         lambda db, user: budgets_api.get_budgets(other, user, db), list[schemas.Budget])
            answered(person, "/budgets", lambda db, user: budgets_api.get_budgets(None, user, db), list[schemas.Budget])
            answered(person, "/wishes", lambda db, user: wishes_api.list_wishes(user, db), list[schemas.Wish])
            answered(person, "/wishes/family-plan", lambda db, user: wishes_api.family_plan(user, db),
                     list[schemas.FamilyPlanRow])
            for ident in transactions[::7] + ["t000", "t001", "t002", "nope"]:
                answered(person, f"/inventory/transactions/{ident}",
                         lambda db, user: inventory_view.transaction_view(db, user, ident),
                         schemas.InventoryTransaction)
            for ident in assets + ["nope"]:
                if person in ("admin", "mum", "dad"):
                    answered(person, f"/inventory/assets/{ident}",
                             lambda db, user: inventory_view.asset_view(db, user, ident), schemas.InventoryAsset)
            with Session(engine, autoflush=False) as db:
                user = db.get(models.User, person)
                i18n.set_current(user.language)
                files = export_api.build_files(db, user)
                exports.append({"person": person, "files": [[name, text] for name, text in files.items()]})
    i18n.set_current(None)
    engine.dispose()
    return {"setup": setup, "cases": cases, "exports": exports}


@table("api/testdata/wish_steps.json")
def wish_steps():
    """Random changes of the views' wishes: each answer and the wishes table after it."""
    from app import wishes_api

    rng = random.Random(83)
    setup = views_setup()
    engine = views_database("wishes", setup)
    columns = ["id", "name", "estimate", "notes", "owner_id", "split_id", "best_price", "best_shop", "best_url",
               "best_checked", "position", "family_position", "bought_on"]
    query = "SELECT " + " || '|' || ".join(f'quote("{c}")' for c in columns) + " FROM wishes ORDER BY id"
    steps = []
    for _ in range(400):
        person = rng.choice(["mum", "mum", "dad", "dad", "admin", "teen", "shy"])
        wish = f"w{rng.randrange(30):02d}"
        op = rng.choice(["move", "move", "move", "move", "pin", "unpin", "bought", "open", "put", "delete"])
        if op == "delete" and rng.random() < 0.8:
            op = "move"
        base = f"/wishes/{wish}"
        with Session(engine, autoflush=False) as db:
            user = db.get(models.User, person)
            i18n.set_current(user.language)
            if op == "move":
                method, path = "POST", base + "/move"
                body = {"list": rng.choice(["own", "family"]), "direction": rng.choice(["up", "down"])}
                call = lambda: wishes_api.move_wish(wish, schemas.WishMove(**body), user, db)  # noqa: E731
            elif op in ("pin", "unpin"):
                method, path, body = "POST" if op == "pin" else "DELETE", base + "/family-plan", None
                function = wishes_api.add_to_family_plan if op == "pin" else wishes_api.remove_from_family_plan
                call = lambda: function(wish, user, db)  # noqa: E731
            elif op in ("bought", "open"):
                method, path = "POST" if op == "bought" else "DELETE", base + "/bought"
                body = rng.choice([{}, {"bought_on": "2026-10-01"}]) if op == "bought" else None
                if op == "bought":
                    call = lambda: wishes_api.mark_bought(wish, schemas.WishBought(**body), user, db)  # noqa: E731
                else:
                    call = lambda: wishes_api.mark_open(wish, user, db)  # noqa: E731
            elif op == "put":
                method, path = "PUT", base
                body = {"name": f"Changed {len(steps)}", "estimate": rng.choice([None, 12.345, 0, 80])}
                body |= rng.choice([
                    {"owner_id": rng.choice(["mum", "dad", "teen", "admin", "kim", "nobody"])},
                    {"split_id": rng.choice(["half", "third", "nope"])},
                    {"owner_id": "mum", "split_id": "half"}, {},
                ])
                call = lambda: wishes_api.update_wish(wish, schemas.WishIn(**body), user, db)  # noqa: E731
            else:
                method, path, body = "DELETE", base, None
                call = lambda: wishes_api.delete_wish(wish, user, db)  # noqa: E731
            step = {"person": person, "method": method, "path": path, "body": body}
            try:
                with frozen_today():
                    value = call()
                if op != "delete":
                    value = schemas.Wish.model_validate(value).model_dump(mode="json")
                step |= {"status": 200, "answer": value}
            except HTTPException as error:
                step |= {"status": error.status_code, "answer": {"detail": error.detail}}
        with engine.connect() as connection:
            step["wishes"] = [line for [line] in connection.exec_driver_sql(query)]
        steps.append(step)
    i18n.set_current(None)
    engine.dispose()
    return {"setup": setup, "steps": steps}


# ---- Reading receipts and asking about spending: what is filtered, sent and taken from an answer ----

PERSONAL_TEXTS = [
    "",
    "Brot 3.50\nTotal 3.50",
    "Von: Max Muster <max.muster@example.ch>\nBrot 3.50",
    "  > An: Erika Beispiel\r\n> Cc : Beispiel AG\r\nBrot 3.50\r\n",
    "FROM: a\nTo:b\nBcc:\tc\nReply-To: d\nKopie: e\nAntwort an: f\nDe: g\nÀ: h\nà : i\nan: j",
    "Date: Fri\nSubject: Ihre Bestellung 4711\nLieferant: X\nVonlaufen: 3.50",
    "Kunde an: Max Muster 3.50\nTotal an der Kasse: 3.50",
    "kopİe: x\nKopıe: y\nAn:\nBrot",
    "info@example.ch, é@example.ch, josé.müller+shop@bücher.example.ch",
    "a@b, a@b.c, @example.ch, x.y@z-w.example.co.uk. Ende",
    "٤@example.ch ²@x.ch _@_._",
    "079 123 45 67",
    "+41 79 123 45 67 und +41791234567",
    "0041 44 123 45 67, 0041441234567",
    "044 123 45 67 044/123 45 67 044-123-45-67",
    "Tel.079 123 45 67. Tel:(044) 123 45 67",
    "x0791234567 ü0791234567 é079 123 45 67 ß0041 44 123 45 67",
    "0791234567x 079 123 45 67ü 079 123 45 678 0791234567_",
    "CH93 0076 2011 6238 5295 7",
    "079\t123\t45\t67 079  123 45 67",
    "0٧9 123 45 67 ０79 123 45 67",
    "41 79 123 45 67 1+41 79 123 45 67 00 41 79 123 45 67 100411234567890",
    "Überweisung an Zoë Muster, 079 123 45 67",
    "Total 12.50\x0cSeite 2",
    "an: Max\u2028to: Erika",
]

HTML_PAGES = [
    "<html><script>steal()</script><p>Total CHF 12.50</p></html>",
    "<html>\r\n<head><title>Quittung &amp; Dank</title><style>p { color: red }</style></head>\r\n<body>\r\n"
    "<div>Brot</div>\r\n<div>3.50&nbsp;CHF</div>\r\n\r\n\r\n<table><tr><td>Total</td><td>3.50</td></tr></table>"
    "</body>\r\n</html>\r\n",
    "a<br>b<br/>c<br />d<P>e</P><ul><li>f<li>g</ul><h1>h</h1><span>i</span><b>j</b>",
    "<p>&lt;kein Tag&gt; &euro; &#128; &#x41; &unknown; &amp &copy2026 Z&uuml;rich</p>",
    "<p><!-- versteckt 9.99 --><![CDATA[x]]><!DOCTYPE html><?pi x?>sichtbar</p>",
    "<noscript><p>ohne 1.00</p></noscript><textarea><p>&amp;</p></textarea><iframe><p>&amp;</p></iframe>",
    "<style>x</style><script><p>a</p></script><script/>danach<style/>auch",
    "</script>vor<script>weg</style>weg</script>nach</style>noch",
    "ein < zwei <3 Franken> 4.50",
    "<p>AT&T Store</p>Fish & Chips 12.50",
    "<p>Total</p>M&M",
    "<p>Total</p>M&M 1.00",
    "<p>Total</p>x &amp; y &lt",
    "<a href='https://example.ch/x?a=1&b=2'>Link</a>",
    "nur Text\n\n\n\nmit Leerzeilen\n \t \nhier\u00a0\n\u3000\nda",
    "<div\nclass='x'\n>mehrzeilig</div>\r\n",
    "<P>gross</P><BR>klein<Div>auch</Div>",
    "<p>offen",
    "<p>ohne Ende <b",
]


def raw_mail(*lines, body=b""):
    return ("\r\n".join(lines) + "\r\n\r\n").encode() + body


def mixed(*parts, boundary="=_b1", kind="mixed", headers=()):
    head = ["From: shop@example.ch", "Subject: Quittung", "MIME-Version: 1.0", *headers,
            f'Content-Type: multipart/{kind}; boundary="{boundary}"']
    body = b"".join(f"--{boundary}\r\n".encode() + part + b"\r\n" for part in parts)
    return raw_mail(*head, body=body + f"--{boundary}--\r\nepilogue 9.99\r\n".encode())


def mime(kind, body, *headers):
    return raw_mail(f"Content-Type: {kind}", *headers, body=body)


def b64(data):
    return base64.encodebytes(data).replace(b"\n", b"\r\n")


PLAIN = 'text/plain; charset="utf-8"'
# A 2 × 2 PNG, written out so that the table doesn't depend on a library's compression
TINY_PNG = base64.b64decode(
    "iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAC0lEQVR4nGNggAEAAAoAAc6e0boAAAAASUVORK5CYII="
)


def receipt_mails():
    """Invented mails: charsets, encodings, nesting, attachments, broken ones."""
    sys.path.insert(0, str(ROOT / "tests"))
    from files import pdf_with_text

    pdf = pdf_with_text(["Velo-Hose 79.90"])
    attached = mime("application/pdf", b64(pdf), "Content-Transfer-Encoding: base64",
                    'Content-Disposition: attachment; filename="q.pdf"')
    image = mime("image/png", b64(TINY_PNG), "Content-Transfer-Encoding: base64",
                 "Content-Disposition: ATTACHMENT; filename*=utf-8''Beleg%20%C3%BC.png")
    words = "Von: Zoë Müller\r\nAn: zoe@example.ch\r\nTel. 079 123 45 67\r\nKäse 12.50\r\n".encode()
    html = "<html><body><p>Brot&nbsp;3.50</p><script>x</script><p>Total 3.50</p></body></html>".encode()
    mails = {
        "simple": mime(PLAIN, words, "Subject: =?utf-8?q?Quittung_f=C3=BCr_Zo=C3=AB?=", "Content-Transfer-Encoding: 8bit"),
        "no content type": raw_mail("Subject: x", body=words),
        "latin-1 qp": mime("text/plain; charset=ISO-8859-1",
                           b"K=E4se 12.50 =\r\nweiter=\nund=3D=3d== =zz =\r\nEnde=", "Content-Transfer-Encoding: Quoted-Printable"),
        "windows-1252": mime("text/plain; charset=windows-1252", b"\x80 12.50 \x93Brot\x94"),
        "latin-9": mime("text/plain; charset=iso-8859-15", b"\xa4 12.50"),
        "cp1252 alias": mime("text/plain; charset=cp1252", b"\x80 1.00"),
        "utf-16": mime("text/plain; charset=utf-16", "Brot 3.50".encode("utf-16"), "Content-Transfer-Encoding: 8bit"),
        "broken utf-8": mime(PLAIN, b"A\xc3 B\xe2\x82 C\xf0\x90\x80 D\xed\xa0\x80 E\xff 1.00"),
        "ascii with 8 bit": mime("text/plain; charset=us-ascii", "Käse 1.00".encode()),
        "cp850": mime("text/plain; charset=cp850", b"K\x84se 1.00"),
        "ibm850": mime("text/plain; charset=IBM850", b"K\x84se 1.00"),
        "cp437": mime("text/plain; charset=cp437", b"K\x84se 1.00"),
        "single quotes, taken as none": mime("text/plain; charset='utf-8'", "Käse 1.00".encode()),
        "single quotes inside double ones": mime("text/plain; charset=\"'utf-8'\"", "Käse 1.00".encode()),
        "base64": mime(PLAIN, b64(words), "Content-Transfer-Encoding: BASE64"),
        "base64 broken": mime(PLAIN, b"QnJvdCAzLjUw!!\r\n", "Content-Transfer-Encoding: base64"),
        "base64 no padding": mime(PLAIN, b"QnJvdCAzLjU", "Content-Transfer-Encoding: base64"),
        "html only": mime("text/html; charset=utf-8", html),
        "alternative": mixed(mime(PLAIN, b"Plain 1.00"), mime("text/html", html), kind="alternative"),
        "alternative html first": mixed(mime("text/html", html), mime(PLAIN, b"Plain 1.00"), kind="alternative"),
        "empty plain beside html": mixed(mime(PLAIN, b""), mime("text/html", html), kind="alternative"),
        "nested": mixed(mixed(mixed(mime(PLAIN, b"tief 1.00"), boundary="c", kind="alternative"), boundary="b",
                              kind="related")),
        "related starts with html": mixed(mime("text/html", html), mime("image/png", b""), kind="related"),
        "related with start": mixed(
            mime(PLAIN, b"eins 1.00", "Content-ID: <a>"), mime(PLAIN, b"zwei 2.00", "Content-ID: <b>"),
            kind='related; start="<b>"'),
        "plain in an attached mail is not the body": mixed(
            mime("message/rfc822", mime(PLAIN, b"innen 5.00"))),
        "attached text is not the body": mixed(
            mime(PLAIN, b"Anhang 5.00", "Content-Disposition: attachment"), mime("text/html", html)),
        "inline text": mixed(mime(PLAIN, b"inline 5.00", "Content-Disposition: inline")),
        "digest": mixed(raw_mail("X: y", body=mime(PLAIN, b"digest 5.00")), kind="digest"),
        "pdf attached, no amount": mixed(mime(PLAIN, b"Im Anhang."), attached),
        "pdf attached, amount in text": mixed(mime(PLAIN, b"Total 79.90"), attached),
        "pdf in an attached mail": mixed(mime(PLAIN, b"weiter"), mime("message/rfc822", mixed(attached, boundary="in"))),
        "pdf inline is not taken": mixed(mime(PLAIN, b"Im Anhang."), mime("application/pdf", pdf)),
        "picture attached": mixed(mime(PLAIN, b""), image),
        "attachment that is none": mixed(mime(PLAIN, b"x"), mime("application/pdf", b"not a pdf",
                                                                 "Content-Disposition: attachment")),
        "gif attachment is not taken": mixed(mime(PLAIN, b"ohne"), mime("image/gif", b"GIF89a",
                                                                        "Content-Disposition: attachment")),
        "no boundary": mime("multipart/mixed", b"Total 3.50"),
        "boundary never found": mime('multipart/mixed; boundary="nie"', b"Total 3.50"),
        "not closed": mime('multipart/mixed; boundary="x"', b"preamble\r\n--x\r\nContent-Type: text/plain\r\n\r\n1.00"),
        "content type without a slash": mime("plain", b"Total 3.50"),
        "only a picture": mime("image/png", b64(TINY_PNG), "Content-Transfer-Encoding: base64"),
        "empty": mime(PLAIN, b""),
        "blank": mime(PLAIN, b" \r\n \r\n"),
        "bare newlines": b"From: a@example.ch\nSubject: x\nContent-Type: text/plain\n\nVon: A\nBrot 3.50\n",
        "body without blank line": b"Subject: x\r\nBrot 3.50\r\nTotal 3.50\r\n",
        "forwarded": mime(PLAIN, (
            "Hallo\r\n\r\n---------- Forwarded message ---------\r\nVon: Max Muster <max@example.ch>\r\n"
            "Date: Fri, 23 Oct 2026\r\nSubject: Bestellung 4711\r\nTo: <familie@example.ch>\r\nAn: Erika Beispiel\r\n"
            "Lieferadresse: Musterweg 1, Tel. +41 79 123 45 67\r\nBrot 3.50\r\nTotal 3.50\r\n").encode()),
    }
    return mails


@table("receiptfiles/testdata/filters.json")
def receipt_filters():
    mails = []
    for name, raw in receipt_mails().items():
        message = email_message(raw)
        attachment = None
        if not receipt_files.AMOUNT.search(receipt_files.mail_text(message).strip()):
            attachment = receipt_files.mail_attachment(message)
        case = {"name": name, "raw": base64.b64encode(raw).decode()}
        if attachment:
            # What a PDF's text or a picture becomes isn't Python's byte for byte: only which attachment is read
            case["attachment"] = attachment[0]
            case["data"] = base64.b64encode(attachment[1]).decode()
        else:
            try:
                case["text"] = receipt_files.ai_content("message/rfc822", raw)[0]["text"]
            except receipt_files.Unreadable:
                case["unreadable"] = True
        mails.append(case)
    return {
        "personal": [{"text": t, "out": receipt_files.without_personal(t)} for t in PERSONAL_TEXTS],
        "html": [{"html": h, "out": receipt_files.html_text(h)} for h in HTML_PAGES],
        "mails": mails,
    }


def email_message(raw):
    import email
    import email.policy

    return email.message_from_bytes(raw, policy=email.policy.default)


@contextmanager
def the_ai(answer="{}", refuse_schema=False, reads="30", language="de"):
    """The AI's settings and service: what would be sent is remembered, `answer` is what it says."""
    import io
    import urllib.error

    sent = []

    def service(request, timeout):
        sent.append(request.data.decode())
        if refuse_schema and b"response_format" in request.data:
            raise urllib.error.HTTPError(request.full_url, 400, "Bad Request", {}, None)
        return io.BytesIO(json.dumps({"choices": [{"message": {"content": answer}}]}).encode())

    kept = receipt_ai.urllib.request.urlopen
    values = {"INFOMANIAK_AI_TOKEN": "tok", "INFOMANIAK_AI_PRODUCT_ID": "pid", "RECEIPT_AI_READS_PER_HOUR": reads}
    os.environ.update(values)
    receipt_ai.urllib.request.urlopen = service
    receipt_ai.InfomaniakClient.schema_supported = True
    i18n.set_current(language)
    try:
        yield sent
    finally:
        receipt_ai.urllib.request.urlopen = kept
        receipt_ai.InfomaniakClient.schema_supported = True
        i18n.set_current(None)
        for name in values:
            del os.environ[name]


ANSWERS = [
    "", "Ich kann das nicht lesen.", "[1, 2]", "{}", "{kaputt}", '{"a": 1} und {"b": 2}', 'x ```json\n{"total": 5}\n``` y',
    '{"shop": "Migros", "date": "2026-10-20", "total": 83.40, "items": [{"name": "Brot", "amount": "3,50", '
    '"category": "lebensmittel", "tags": []}, {"name": "Velo-Hose", "amount": "CHF 79.90", "category": "CLOTHING", '
    '"tags": ["velo", "Erfunden", "VELO", "Äpfel"]}]}',
    '{"total": 10, "items": [{"name": "Ding", "amount": 7, "category": "Erfunden"}, {"name": "Rabatt", '
    '"amount": -1.5, "category": "Groceries"}, {"name": "Kaputt", "amount": "viel", "category": "Groceries"}]}',
    '{"shop": null, "date": null, "total": null, "items": null}',
    '{"shop": 12, "date": 20261020.5, "total": "1\'234.55", "items": [1, "x", null, {}, {"name": "  ", "amount": true}, '
    '{"name": 0, "amount": 0.0, "tags": "velo"}, {"name": 7.0, "amount": "-2.00"}, {"name": false, "amount": "’5"}]}',
    '{"shop": "' + "s" * 130 + ' ", "date": "2026-10-01T10:00:00", "total": "5.00", "items": [{"name": "  '
    + "x" * 200 + '", "amount": 5, "category": "Groceries"}]}',
    '{"total": 0, "items": []}', '{"items": [{"amount": 0.1}, {"amount": 0.2}]}', '{"total": 0.3, "items": '
    '[{"amount": 0.1}, {"amount": 0.2}]}', '{"total": 2.675, "items": [{"amount": 1.005}, {"amount": "1,005"}]}',
    '{"total": 1, "items": [' + ",".join(['{"name": "a", "amount": 0.01}'] * 150) + "]}",
    '{"total": 1, "total": 2}', '{"total": true}', '{"total": "abc", "items": {"a": 1}}',
]

AI_CATEGORIES = [
    # id, name, type, system_key, default_key
    ("c-food", "Groceries", "EXPENSE", None, "GROCERIES"), ("c-clothes", "Clothing", "EXPENSE", None, "CLOTHING"),
    ("c-own", 'äpfel "&" <Co>', "EXPENSE", None, None), ("c-zoo", "Zoo", "EXPENSE", None, None),
    ("c-unsorted", "Unsorted", "EXPENSE", "UNSORTED", None), ("c-pay", "Salary", "INCOME", None, "SALARY"),
    ("c-other", "Other Income", "INCOME", "OTHER_INCOME", None), ("c-gift", "Götti-Batzen", "INCOME", None, None),
    ("c-settle", "Settle up", "TRANSFER", "SETTLE_UP", None),
]
AI_TAGS = [("t-velo", "Velo"), ("t-apple", "Äpfel"), ("t-garden", "garden"), ("t-zebra", "Zebra")]
BANK_TEXTS_OUT = [
    "Coop Stans", "TWINT an Max Muster", "TWINT Zahlung Kiosk", "TWINTED an x", "Überweisung an Erika",
    "überweisung AN Zoë", "Zahlung von Zoë", "Dauerauftrag  an Vermieter", "Gutschrift\tfrom x", "xÜberweisung an y",
    "éZahlung an y", "Zahlung anders", "Zahlung annähernd", "Auftrag to", "TRANSFER TO x", "Payment from y",
    "Zahlung an", "Migros “Zürich” \\ 😀", "TWINT erhalten", "Mastercard TWINT: +41 79 … gesendet", "TWINT ansehen",
    "twint İan", "TWİNT an x", "Zahlung\nan x",
]
ARTICLE_NAMES = ["Brot", "Zahnpasta \"fresh\"", "Äpfel 1kg", "Bier & Wein", "Ünknown"]


def ai_session(name, language="de"):
    setup = [
        "INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active, settings, failed_logins, "
        "lockouts, wrong_pins, token_version) VALUES ('u', 'mum', 'PARENT', 1, 0, 1, '{}', 0, 0, 0, 0)"
    ]
    quoted = lambda v: "NULL" if v is None else "'" + v.replace("'", "''") + "'"
    for ident, name_, kind, system, default in AI_CATEGORIES:
        values = ", ".join(map(quoted, (ident, name_, kind, system, default)))
        setup.append(f"INSERT INTO categories (id, name, type, system_key, default_key, is_global) VALUES ({values}, 1)")
    for ident, tag in AI_TAGS:
        setup.append(f"INSERT INTO tags (id, name) VALUES ('{ident}', '{tag}')")
    return Session(views_database(name, setup))


@table("ai/testdata/ai.json")
def ai_texts():
    categories = {"groceries": "c-food", "lebensmittel": "c-food", "clothing": "c-clothes", "äpfel": "c-own"}
    tags = {"velo": "t-velo", "äpfel": "t-apple"}
    shown = ["Lebensmittel", 'äpfel "&" <Co> {x}']
    prompts, texts, articles = [], [], []
    for lang in ("de", "en", "fr"):
        for names in ((shown, ["Velo", "Äpfel"]), ([], [])):
            prompts.append({"lang": lang, "categories": names[0], "tags": names[1],
                            "out": receipt_ai.prompt(names[0], names[1], lang)})
            articles.append({"lang": lang, "categories": names[0], "tags": names[1], "names": ARTICLE_NAMES,
                             "out": receipt_ai.article_prompt(names[0], names[1], ARTICLE_NAMES, lang)})
        out, in_ = ['a "b" \\ \n\t\x01 € 😀 \u2028', "Äpfel"], []
        texts.append({"lang": lang, "expense": shown, "income": ["Lohn"], "texts_out": out, "texts_in": in_,
                      "out": receipt_ai.text_prompt(shown, ["Lohn"], out, in_, lang)})
    parsed = []
    for answer in ANSWERS:
        case = {"answer": answer}
        try:
            case["draft"] = json.dumps(receipt_ai.parse(answer, categories, tags, "c-unsorted"))
        except ValueError:
            case["refused"] = True
        parsed.append(case)
    amounts = [3.5, "3,50", "CHF 3.50", "-2.00", 2.675, -0.001, 7, "1'234.5", "1’234,55", "x", "", None, True, [1],
               "Fr. -.50", "12.-", "٣.٥", "3.5.5", "-3 ,5", {"a": 1}]
    allowed_out = {"groceries": "Lebensmittel", "lebensmittel": "Lebensmittel"}
    allowed_in = {"salary": "Lohn", "lohn": "Lohn"}
    out, in_ = ["Coop", "Kiosk", "A", "B", "C"], ["Arbeit", "Coop"]
    parsed_texts, parsed_articles = [], []
    for answer in [
        "", "x", "[]", "{kaputt}", "{}",
        'Gern: {"Coop": " GROCERIES ", "Kiosk": "Salary", "Arbeit": "lohn", "A": null, "B": 5, "C": ["Groceries"], "Z": "Lohn"}',
    ]:
        case = {"answer": answer}
        try:
            case["found"] = receipt_ai.parse_texts(answer, allowed_out, allowed_in, out, in_)
        except ValueError:
            case["refused"] = True
        parsed_texts.append(case)
    for answer in [
        "", "[]", "{kaputt}",
        '{"Brot": {"category": " Groceries ", "tags": ["Velo", " velo ", "ÄPFEL", "x", 1]}, "A": {"category": "nix"}, '
        '"B": "Groceries", "C": {"category": "lebensmittel", "tags": "velo"}, "D": {"tags": ["velo"]}, '
        '"E": {"category": "groceries"}}',
    ]:
        case = {"answer": answer, "names": ["Brot", "A", "B", "C", "D", "E", "F"]}
        try:
            case["found"] = receipt_ai.parse_articles(answer, categories, tags, case["names"])
        except ValueError:
            case["refused"] = True
        parsed_articles.append(case)
    requests = []
    parts = [
        [{"type": "text", "text": 'Frage "x" \\ \n <a&b> äöü € 😀 \u2028 \x7f \x01'}],
        [{"type": "text", "text": "q"}, {"type": "image_url", "image_url": {"url": "data:image/jpeg;base64,/9j/4+A="}}],
    ]
    for content in parts:
        for schema in (None, spending_ask.SCHEMA):
            with the_ai(refuse_schema=True) as sent:
                settings = receipt_ai.Settings("tok", "pid", receipt_ai.DEFAULT_MODEL, 30)
                receipt_ai.InfomaniakClient(settings).complete(content, schema=schema)
                requests.append({"content": content, "schema": schema is not None, "sent": sent})
    return {
        "prompts": prompts,
        "text_prompts": texts,
        "article_prompts": articles,
        "parse": parsed,
        "amounts": [{"value": json.dumps(v), "amount": receipt_ai.amount(v)} for v in amounts],
        "parse_texts": parsed_texts,
        "parse_articles": parsed_articles,
        "people": [{"text": t, "found": bool(receipt_ai.PERSON_TO_PERSON.search(t))} for t in BANK_TEXTS_OUT],
        "requests": requests,
    }


@table("api/testdata/ai_requests.json")
def ai_requests():
    """The whole requests the app sends for a family, byte for byte, and what it answers."""
    cases = []
    mail = b"From: shop@example.ch\r\nSubject: Quittung\r\n" + receipt_mails()["forwarded"]
    draft = ('{"shop": "Muster", "date": "2026-10-23", "total": 7, "items": [{"name": "Brot", "amount": 3.5, '
             '"category": "Lebensmittel", "tags": ["velo"]}]}')
    query = ('{"kind": "expense", "category": "groceries", "tag": null, "from": "2026-09", "to": "2026-10", '
             '"compare": true}')
    kept_today = reports.today
    reports.today = lambda: date(2026, 11, 15)
    try:
        for lang in ("de", "en"):
            with ai_session(f"ai-{lang}") as db:
                user = db.get(models.User, "u")
                with the_ai(draft, language=lang) as sent:
                    answer = receipt_ai.ai_draft(db, receipt_ai.file_content("m.eml", mail))
                    cases.append({"name": "read", "lang": lang, "sent": sent, "answer": answer})
                with the_ai(query, language=lang) as sent:
                    body = ask_api.Question(question="  Wie viel für Äpfel & «Velos»?  ")
                    answer = ask_api.ask(body, user, db)
                    cases.append({"name": "ask", "lang": lang, "sent": sent, "answer": answer})
                with the_ai('{"Coop Stans": "lebensmittel"}', language=lang) as sent:
                    found = receipt_ai.suggest(db, user, BANK_TEXTS_OUT, ["Lohn März", "Zahlung von Zoë"])
                    cases.append({"name": "suggest", "lang": lang, "sent": sent, "answer": list(found)})
                with the_ai('{"Brot": {"category": "Lebensmittel", "tags": ["velo"]}}', language=lang) as sent:
                    found = receipt_ai.suggest_articles(db, user, ARTICLE_NAMES)
                    cases.append({"name": "articles", "lang": lang, "sent": sent, "answer": list(found)})
    finally:
        reports.today = kept_today
    return {
        "categories": [list(c) for c in AI_CATEGORIES],
        "tags": [list(t) for t in AI_TAGS],
        "mail": [{"raw": base64.b64encode(mail).decode(), "bank_texts": BANK_TEXTS_OUT, "articles": ARTICLE_NAMES}],
        "cases": cases,
    }


@table("ask/testdata/ask.json")
def asking():
    today = date(2026, 11, 15)
    prompts = []
    for language in ("de", "en", "fr"):
        for question, names, tags in [("Wie viel für Velos? {x} \"y\"", ["Groceries", "Salary"], ["Velo", "Äpfel"]),
                                      ("q", [], [])]:
            prompts.append({"question": question, "categories": names, "tags": tags, "lang": language,
                            "out": spending_ask.prompt(question, names, tags, today, language)})

    def answer(**fields):
        query = {"kind": "expense", "category": None, "tag": None, "from": "2026-11", "to": "2026-11", "compare": False}
        return json.dumps({**query, **fields}, ensure_ascii=False)

    answers = [
        answer(), answer(category="groceries"), answer(category="LEBENSMITTEL"), answer(tag="VELO"),
        answer(tag="äpfel"), answer(kind="income"), answer(kind="income", category="Lohn"),
        answer(kind="income", category="Groceries"), answer(category="Salary"), answer(category="Settle up"),
        answer(category="Yachts"), answer(tag="Boat"), answer(category="Groceries", tag="Velo"), answer(kind="unknown"),
        answer(kind="transfers"), answer(category=""), answer(category=5), answer(tag=5), answer(compare="true"),
        answer(compare=1), answer(compare=True), answer(**{"from": "2026-13"}), answer(**{"from": "2026-00"}),
        answer(**{"from": "2026-11", "to": "2026-10"}), answer(**{"from": "2016-12", "to": "2026-11"}),
        answer(**{"from": "2016-11", "to": "2026-11"}), answer(**{"from": "2026-12", "to": "2026-12"}),
        answer(**{"from": "2026-11", "to": "2027-03"}), answer(**{"from": "1899-12"}), answer(**{"from": "1900-01",
                                                                                              "to": "1900-01"}),
        answer(**{"from": "0000-05", "to": "0000-05"}), answer(**{"from": "2026-11\n"}), answer(**{"from": "2026-11 "}),
        answer(**{"from": "٢٠٢٦-١١"}), answer(**{"from": 202611}), answer(**{"from": None}),
        json.dumps({"kind": "expense", "from": "2026-11", "to": "2026-11", "compare": False}),
        json.dumps({"kind": "expense", "category": None, "tag": None}), "I can't answer that", "{not json}", "[]",
        "Sure:\n```json\n" + answer(category="Groceries") + "\n```", answer() + " {}",
    ]
    parsed = []
    with ai_session("asking") as db:
        for text in answers:
            found = spending_ask.parse(text, db, today)
            case = {"answer": text, "query": None}
            if found is not None:
                case["query"] = {
                    "kind": found.kind.name,
                    "category": found.category.id if found.category else None,
                    "tag": found.tag.id if found.tag else None,
                    "first": found.first.isoformat(), "last": found.last.isoformat(), "compare": found.compare,
                }
            parsed.append(case)
    previous = []
    for first, last in [("2026-11-01", "2026-11-01"), ("2026-01-01", "2026-03-01"), ("2026-01-01", "2026-12-01"),
                        ("2026-02-01", "2036-01-01"), ("1900-01-01", "1900-01-01")]:
        found = spending_ask.previous(spending_ask.Query(
            models.CategoryType.EXPENSE, None, None, date.fromisoformat(first), date.fromisoformat(last), True))
        previous.append({"first": first, "last": last, "before": [d.isoformat() for d in found]})
    return {
        "categories": [list(c) for c in AI_CATEGORIES],
        "tags": [list(t) for t in AI_TAGS],
        "prompts": prompts,
        "parse": parsed,
        "previous": previous,
    }


@table("api/testdata/converted.json")
def converted():
    """What tools/converters write for the inputs of the two tests of test_converters.py that import into the app."""
    import contextlib
    import io
    import tempfile
    from pathlib import Path

    sys.path[:0] = [str(ROOT / "tests"), str(ROOT)]
    from test_converters import EXPORT, HEADER, IBAN, MIGROS_HEADER, RECEIPTS, SCHEMA, line
    from tools.converters import bank, migros

    end_to_end = [
        line("2026-09-01", "Gutschrift ACME AG", 100.0, 100.0),
        line("2026-09-01", "Einkauf TWINT MIGROS MM BEISPIEL", -34.25, 65.75),
        line("2026-09-02", "Einkauf MIGROS MM BEISPIEL 02.09.2026, 09:00, Debit Mastercard-Nr. 1x", -1.7, 64.05),
        line("2026-09-03", "Zahlung Telco AG", -14.05, 50.0),
    ]
    accounts = f'[bank.accounts]\n"{IBAN}" = {{ account = "Household" }}\n'
    configs = {
        "cli": accounts + '[[bank.rules]]\nmatch = "MIGROS"\naction = "transfer"\n'
        '[[bank.rules]]\nmatch = "Telco"\ncategory = "Utilities"\n',
        "end to end": accounts
        + '[[bank.rules]]\nmatch = \'^Einkauf (TWINT )?MIGROS\'\naction = "transfer"\nto_account = "Migros"\n'
        "[[bank.rules]]\nmatch = '^Gutschrift ACME'\ncategory = \"Salary\"\n"
        '[migros]\naccount = "Migros"\n',
    }
    files = []
    with tempfile.TemporaryDirectory() as folder, contextlib.redirect_stdout(io.StringIO()):
        root = Path(folder)
        (root / "schema.json").write_text(json.dumps(SCHEMA))
        for name, lines in (("cli", EXPORT), ("end to end", end_to_end)):
            (root / "converter.toml").write_text(configs[name], encoding="utf-8")
            args = ["--config", str(root / "converter.toml"), "--schema", str(root / "schema.json")]
            (root / "bank.csv").write_text("\n".join([HEADER, *lines]) + "\n", encoding="utf-8")
            assert bank.main([str(root / "bank.csv"), *args]) == 0
            out = {"name": name, "bank": (root / "bank-import.csv").read_text(encoding="utf-8")}
            if name == "end to end":
                receipts = root / "kassenbeleg.csv"
                receipts.write_text("\n".join([MIGROS_HEADER, *RECEIPTS]) + "\n", encoding="utf-8")
                assert migros.main([str(receipts), *args]) == 0
                out["migros"] = (root / "kassenbeleg-import.csv").read_text(encoding="utf-8")
            files.append(out)
    return {"files": files}


def bank_lines(rng, count):
    """Invented lines of a bank export: the raw cells of one line each."""
    words = ["Zahlung", "Gutschrift", "Übertrag", "TWINT", "Bäckerei", "Muster", "AG", "Überall", "Öl", "Zürich",
             "Café", "naïve", "Straße", "ÄÖÜ", "é", "ß", "E-Banking", "von", "an", "M.", "&", "1x", "(Beispiel)"]
    ibans_in_text = ["CH56 0483 5012 3456 7800 9", "CH9300762011623852957", "DE89370400440532013000",
                     "ch56 0483 5012", "ÄCH9300762011623852957", "CH9300762011623852957Ö", "éCH56 0483 5012 3456 7800 9",
                     "LI21 0881 0000 2324 013A A", "XCH9300762011623852957", "CH93\u00a00076 2011 6238 5295 7"]
    cards = ["Debit Mastercard-Nr. 123456xxxxxx1234", "Mastercard-Nr.1x", ", Debit Visa-Nr. 4000XXXX", "Konto-Nr. 12",
             "Üdebit-Nr. 9"]
    amounts = ["-22.10", "100", "-5.5", "0", "0.00", "-0.0", "1'234.50", "-12’000.00", "1234.565", "-0.005", "0.015",
               "abc", "", " 7.5 ", "+3", "1e3", "-1_000.5", ".5", "5.", "12,50", "١٢.٥", "99999999.999"]
    days = ["2026-09-01 00:00:00.0", "2026-03-29 00:00:00.0", "2026-10-25 00:00:00.0", "2026-09-01", "20260901",
            "01.09.2026", "", "2026-13-01 00:00:00.0", "2026-W36-2", "2028-02-29 00:00:00.0"]
    merchants = ["Bäckerei Muster", "MIGROS MM BEISPIEL", "Kiosk  Öl", "Shop AG, Zürich", "CH56 0483 5012"]
    out = []
    for _ in range(count):
        if rng.random() < 0.3:
            day = f"{rng.randrange(1, 29):02d}.{rng.choice([3, 10, 9]):02d}.{rng.choice([2025, 2026])}"
            day = rng.choice([day, "29.03.2026", "25.10.2026"])
            time = rng.choice(["08:45", "02:30", "00:00", "23:59"])
            text = f"Einkauf {rng.choice(merchants)} {day}, {time}"
            text += rng.choice(["", ", Debit Mastercard-Nr. 123456xxxxxx1234", " Debit Visa-Nr. 1", ",", " x"])
        else:
            parts = [rng.choice(words) for _ in range(rng.randrange(1, 6))]
            if rng.random() < 0.5:
                parts.insert(rng.randrange(len(parts) + 1), rng.choice(ibans_in_text))
            if rng.random() < 0.3:
                parts.insert(rng.randrange(len(parts) + 1), rng.choice(cards))
            text = rng.choice([" ", "  ", " \u00a0", "\t"]).join(parts)
            if rng.random() < 0.05:
                text = "Ü" * 210
        iban = rng.choice(["CH9300762011623852957", "CH56 0483 5012 3456 7800 9", "ch93 0076 2011 6238 5295 7", ""])
        booked = rng.choice(days[:3] * 4 + days)
        valuta = rng.choice([booked, "", "2026-09-02 00:00:00.0", "x"])
        out.append([iban, booked, text, rng.choice(amounts), rng.choice(amounts), valuta])
    return out


def quoted(cell):
    return '"' + cell.replace('"', '""') + '"' if any(c in cell for c in ';"\n') else cell


@table("bankcsv/testdata/references.json")
def references():
    """bank_csv's rows of invented exports: UTF-8, with a byte order mark and as Windows-1252."""
    from app.import_api import FIELDS

    rng = random.Random(1111)
    header = "IBAN;Booked At;Text;Credit/Debit Amount;Balance;Valuta Date"
    files = []
    for encoding, count in (("utf-8", 120), ("utf-8-sig", 40), ("cp1252", 40), ("utf-8", 200)):
        lines = []
        while len(lines) < count:
            cells = bank_lines(rng, 1)[0]
            text = ";".join(quoted(c) for c in cells)
            try:
                text.encode(encoding)
            except UnicodeEncodeError:
                continue
            lines.append(text)
        data = ("\n".join([header, *lines]) + "\n").encode(encoding)
        rows = []
        for r in bank_csv.rows(bank_csv.decode(data), FIELDS):
            rows.append(
                {
                    **{f: r[f] for f in ("date", "amount", "category", "description", "reference")},
                    "line": r["_line"],
                    "iban": r["_iban"],
                    "booked": r["_booked"].isoformat() if r["_booked"] else None,
                    "valuta": r["_valuta"].isoformat() if r["_valuta"] else None,
                    "balance": None if r["_balance"] is None else repr(r["_balance"]),
                    "skip": r["_skip"],
                }
            )
        files.append({"data": base64.b64encode(data).decode(), "rows": rows})
    failing = []
    for text in ("Einkauf X 31.02.2026, 08:00", "Einkauf X 01.13.2026, 08:00", "Einkauf X 01.09.2026, 24:00",
                 "Einkauf X 00.09.2026, 08:00", "Einkauf X 01.09.0000, 08:00"):
        data = f"{header}\nCH9300762011623852957;2026-09-01 00:00:00.0;{text};-5;10;\n"
        try:
            bank_csv.rows(data, FIELDS)
            raised = False
        except ValueError:
            raised = True
        failing.append({"text": data, "raises": raised})
    return {"files": files, "failing": failing}


@table("importer/testdata/texts.json")
def import_texts():
    """import_api.parse_file of JSON and CSV files: the rows, or what is refused."""
    from app.import_api import FIELDS, parse_file

    values = ['5', '5.0', '-0.0', '0', '1e3', '1E400', '-1e400', '123456789012345678901234567890', '0.1',
              '1e-5', '1e16', '1.5e22', 'true', 'false', 'null', '"  x  "', '""', '[]', '{}', '[1, "a", null, true]',
              '{"a": [1.5, {"b": "it\'s"}], "a": 2}', '"\\u00e4\\u0000"', '["\\n\\t\'\\"", "ä\u00a0\u200b"]',
              'NaN', 'Infinity', '-Infinity', '"\\ud83d\\ude00"', '[["x"]]']
    files = [("a.json", "[" + ",".join(
        '{"date": %s, "amount": %s, "description": %s, "for": %s}' % (v, v, v, v) for v in values) + "]")]
    files.append(("a.json", '{"transactions": [{"account": "Bank", "extra": 1}, {}]}'))
    bad = ["{not json", "[", "[1,]", '{"a":}', '{"a" 1}', '{"a":1,}', '"abc', '[1] x', '{"a":"\\x"}', '{"a":"\x01"}',
           '{"transactions": 5}', '[1]', '{}', '{"transactions": []}', "[]", '5', '"x"', "[\n{},\n  oops]", "{'a':1}",
           '[01]', '[1.]', '[+1]', '[tru]', "[\u00a0]", '\ufeff[]', '[{"date":"x"}]   \n\n  x']
    files += [("a.json", text) for text in bad]
    files += [("x.txt", "  \n\t[{}]"), ("x.JSON", "5")]
    csvs = [
        "date,account\n1,2\n", "Date ; Account;Category\n 1 ;\"a;b\";c\n\n;;\n", "date,date\n1,2\n",
        "a,b\n", "", "\n", "date\n\"multi\nline\"\nnext\n", "date,account\r\n1,2\r\n3\r\n",
        "date,account\n1,2,3,4\n", "date,description\n1,a\"b\n2,\"open", "date,description\n1,\"a\"b,c\n",
        "DATE,Straße,account\n x ,1, y\u00a0\n", "date,account\n1,\x002\n",
    ]
    files += [("a.csv", text) for text in csvs]
    out = []
    for name, text in files:
        case = {"name": name, "text": text}
        try:
            rows, _ = parse_file(name, text.encode("utf-8"))
            case["rows"] = [[r["_line"], *(r[f] for f in FIELDS)] for r in rows]
        except HTTPException as error:
            case["detail"] = error.detail
        except Exception as error:  # the request fails
            case["fails"] = type(error).__name__
        out.append(case)
    return {"files": out}


@table("pytext/testdata/iso.json")
def iso_values():
    """datetime.fromisoformat and int() of invented and mangled texts."""
    rng = random.Random(1112)
    fixed = [
        "2026-09-01", "20260901", "2026-9-1", "2026-09-01T12", "2026-09-01T12:30", "2026-09-01T1230", "2026-09-01 12:30:45",
        "2026-09-01T12:30:45.1", "2026-09-01T12:30:45,123456789", "2026-09-01T12:30:45.123+02:00", "2026-09-01T12:30Z",
        "2026-09-01T12:30z", "2026-09-01T", "2026-09-01x", "2026-09-01x12", "2026-09-01ü12:00", "2026-09-01T24:00",
        "2026-09-01T24:00:01", "2026-12-31T24:00", "9999-12-31T24:00", "2026-W36", "2026-W36-2", "2026W362", "2026-W53-1",
        "2025-W53-1", "2026-W00-1", "2026-W36-8", "2026-09-01T12:00+24:00", "2026-09-01T12:00+23:59",
        "2026-09-01T12:00-00:00:00.000001", "2026-09-01T12:00+0200", "2026-09-01T12:00+02", "2026-09-01T12:00 +02:00",
        "0001-01-01T00:00+01:00", "0000-01-01", "2026-02-29", "2028-02-29", "2026-09-01T12:00:00+02:00:30",
        "2026-09-01T12.5", "2026-09-01T12:30:45.", "2026-09-01T12:3045", "2026-09-01T1230:45", "２０２６-09-01",
    ]
    alphabet = "0123456789012345-:T .,+ZW x"
    for _ in range(1500):
        base = list(rng.choice(fixed))
        for _ in range(rng.randrange(1, 4)):
            at = rng.randrange(len(base) + 1)
            kind = rng.randrange(3)
            if kind == 0:
                base.insert(at, rng.choice(alphabet))
            elif base and at < len(base):
                if kind == 1:
                    del base[at]
                else:
                    base[at] = rng.choice(alphabet)
        fixed.append("".join(base))
    iso = []
    for text in fixed:
        # Python's patch releases give this offset as 0 or as -1 microsecond (pytext/iso_test.go). It stays in the list
        # above, so that the made-up cases stay the same
        if text == "2026-09-01T12:00-00:00:00.000001":
            continue
        try:
            value = datetime.fromisoformat(text)
        except ValueError:
            iso.append({"text": text, "ok": False})
            continue
        offset = value.utcoffset()
        iso.append(
            {
                "text": text,
                "ok": True,
                "wall": value.replace(tzinfo=None).isoformat(),
                "offset": None if offset is None else offset // timedelta(microseconds=1),
            }
        )
    ints = ["1", " 2 ", "\t-3\n", "+4", "1_000", "1__0", "_1", "1_", "0x1", "", " ", "1.0", "١٢", "００７", "²", "--1",
            "+ 1", "007", "\u00a05\u2003", "\x1c6", "1\x00", "9" * 4300, "9" * 4301, "-" + "0" * 4301]
    numbers = []
    for text in ints:
        try:
            numbers.append({"text": text, "value": str(int(text))})
        except ValueError:
            numbers.append({"text": text, "value": None})
    return {"iso": iso, "int": numbers}


@table("importrules/testdata/rules.json")
def import_rule_matching():
    """import_rules' pattern, find and toml_block."""
    from app import import_rules

    rng = random.Random(1113)
    atoms = ["a", "A", "s", "ſ", "S", "i", "I", "ı", "İ", "k", "K", "\u212a", "µ", "μ", "Μ", "ß", "ẞ", "ss", "σ", "ς",
             "Σ", "β", "ϐ", "θ", "ϑ", "ǅ", "ǆ", "ﬅ", "ﬆ", "é", "É", "e\u0301", "ͅ", "ι", "1", "١", "½", "²", "Ⅳ",
             " ", "-", ".", "_", "&", "/", "*", "(", "\u00a0", "\n", "中", "ά", "Ω", "ω", "\u2126", "ǈ", "ꙋ", "ᲈ", "ₐ"]
    cases = []
    for _ in range(3000):
        text = "".join(rng.choice(atoms) for _ in range(rng.randrange(1, 5)))
        around = lambda: "".join(rng.choice(atoms) for _ in range(rng.randrange(0, 3)))  # noqa: E731
        body = text.strip()
        body = rng.choice([body, body.upper(), body.lower(), body.swapcase(), body.casefold()])
        description = around() + body + around()
        if rng.random() < 0.3:
            description += " " + text.strip()
        found = bool(import_rules.pattern(text).search(description))
        cases.append({"text": text, "description": description, "found": found})
    escapes = []
    for text in ["".join(map(chr, range(128))), "a b#c~d&e", "Café \"x\" \\ $^|", "\u00a0ü\t\r\n\v\f"]:
        income = models.Category(name='Lohn "x" \\', type=models.CategoryType.INCOME)
        transfer = models.Category(name="Transfer", type=models.CategoryType.TRANSFER)
        escapes.append(
            {
                "text": text,
                "category": income.name,
                "toml": import_rules.toml_block(text, income),
                "transfer": import_rules.toml_block(text, transfer),
            }
        )
    return {"cases": cases, "toml": escapes}


@table("importer/testdata/schema.json")
def import_schema_bytes():
    """GET /import/schema as FastAPI writes it, for a family set up with the statements the Go test runs too."""
    from app import import_api

    def text(value):
        return "'" + value.replace("'", "''") + "'"

    setup = [
        "DELETE FROM import_rules",
        "DELETE FROM categories",
        "DELETE FROM users",
    ]
    for uid, name, role, allowance in (
        ("u1", "mum", "PARENT", 1), ("u2", "Dad", "PARENT", 1), ("u3", "timmy", "CHILD", 0), ("u4", "Ärni", "CHILD", 0),
        ("u5", "teen", "CHILD", 1),
    ):
        setup.append(
            "INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active) "
            f"VALUES ('{uid}', {text(name)}, '{role}', {allowance}, 0, 1)"
        )
    setup.append("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('s1', 'u2', 'u1', 'EDIT')")
    for aid, owner, name in (("a1", "u1", "zebra"), ("a2", "u1", "Bank"), ("a3", "u2", "Bank"), ("a4", "u2", "ärger"),
                             ("a5", "u5", 'Teen "Sack"'), ("a6", "u1", "<Cash> & more\u2028")):
        setup.append(
            f"INSERT INTO accounts (id, user_id, name, type) VALUES ('{aid}', '{owner}', {text(name)}, 'BANK')"
        )
    for i, (name, kind, system) in enumerate(
        (("Groceries", "EXPENSE", None), ("apples", "EXPENSE", None), ("Zoo", "EXPENSE", None),
         ("Äpfel", "EXPENSE", None), ("Salary", "INCOME", None), ("Settle up", "TRANSFER", "SETTLE_UP"),
         ("Transfer", "TRANSFER", "TRANSFER"), ("Unsorted", "EXPENSE", "UNSORTED"), ("straße", "INCOME", None),
         ("Strasse 2", "EXPENSE", None))
    ):
        setup.append(
            "INSERT INTO categories (id, name, type, is_global, system_key) "
            f"VALUES ('c{i}', {text(name)}, '{kind}', 1, {text(system) if system else 'NULL'})"
        )
    for i, name in enumerate(("Equal 50/50", "alles")):
        setup.append(f"INSERT INTO splits (id, name, shares) VALUES ('p{i}', {text(name)}, '{{\"u1\": 100}}')")
    for i, name in enumerate(("Velo", "auto")):
        setup.append(
            "INSERT INTO assets (id, name, price, purchase_date, lifespan_years, owner_id) "
            f"VALUES ('i{i}', {text(name)}, 100, '2026-01-01', 5, 'u1')"
        )
    for i, (name, category) in enumerate((("COOP", "c0"), ('Lohn "AG" </x>', "c4"))):
        setup.append(
            "INSERT INTO import_rules (id, text, category_id, receipt_expected, created_at) "
            f"VALUES ('r{i}', {text(name)}, '{category}', 0, '2026-01-0{i + 1} 00:00:00.000000')"
        )
    engine = create_engine("sqlite://")
    models.Base.metadata.create_all(engine)
    out = []
    with Session(engine) as db:
        connection = db.connection()
        for statement in setup:
            connection.exec_driver_sql(statement)
        for user in ("u1", "u5"):
            schema = import_api.import_schema(db.get(models.User, user), db)
            body = json.dumps(schema, ensure_ascii=False, allow_nan=False, indent=None, separators=(",", ":"))
            out.append({"user": user, "schema": body})
    return {"setup": setup, "users": out}


@table("migros/testdata/files.json")
def migros_files():
    """migros_csv.receipts of invented and odd files, with each receipt's time as stored and the converter's prefix."""
    from app import migros_csv, migros_import

    head = migros_csv.HEADER

    def one(day="12.09.2026", clock="11:35:25", store="Filiale Muster", till="270", number="133", article="Brot",
            quantity="1", action="0.00", paid="3.50"):
        return ";".join((day, clock, store, till, number, article, quantity, action, paid))

    days = ["1.9.2026", "01.9.2026", "1.09.2026", "31.02.2026", "29.02.2028", "29.02.2026", "00.01.2026", "32.01.2026",
            "01.13.2026", "01.00.2026", "01.01.26", "01.01.0000", "31.12.9999", "01.01.0001", "٠١.09.2026", "",
            "2026-09-01", "01.01.2026x", "1 .9.2026", "01. 9.2026", "15.06.1890", "15.06.2040", "31.10.2038"]
    clocks = ["", "9:5:1", "09:05", "24:00:00", "23:59:59", "23:59:60", "23:59:61", "23:60:00", "12:00:00 ", "1:2:3",
              "12:00:00x", "١٢:00:00", "12:00:00\u00a0", "  7:00:00"]
    paid = ["1'234.50", "1’000", "3.5e1", "NaN", "Infinity", "", "-0.00", "0.005", "0.015", "2.675", "-0.001", "1_000",
            " +5 ", "5.", ".5", "1,50", "abc", "-", "1e-3", "0x10", "١٢", "99999999999999.999"]
    quantity = ["0", "-0", "0.0", "abc", "", "1", "-1", "0.424", "0e5", "NaN"]
    # Both clock changes: the hour that is missing and the hour that comes twice (the first of them counts)
    changes = [(day, clock) for day in ("29.03.2026", "25.10.2026") for clock in
               ("00:30:00", "01:59:59", "02:00:00", "02:30:00", "02:59:59", "03:00:00", "23:30:00")]
    texts = [head + "\n" + one(day=d) + "\n" for d in days]
    texts += [head + "\n" + one(clock=c) + "\n" for c in clocks]
    texts += [head + "\n" + one(paid=p) + "\n" for p in paid]
    texts += [head + "\n" + one() + "\n" + one(quantity=q, paid="-2.00") + "\n" + one(quantity=q, paid="0") + "\n"
              for q in quantity]
    texts += [head + "\n" + one(day=d, clock=c) + "\n" for d, c in changes]
    texts += [head + "\n" + "\n".join(one(day=d, clock=c, number=str(i)) for i, (d, c) in enumerate(changes)) + "\n"]
    texts += [
        "", head, head + "\n\n;;;\n \n", head + "\nx;y\n", "\ufeff\ufeff" + head + "\n" + one() + "\n",
        head + "\n" + one() + ";mehr;noch mehr\n", head + "\n" + one() + "\nkurz;1\n",
        head + "\n" + one(article='"Brot; dunkel"') + "\n" + one(article='"zwei\nZeilen"', paid="x") + "\n",
        head + "\n" + one(article="a\rb") + "\n", head + "\n" + one(article="Brot#1") + "\n"
        + one(article="Brot", quantity="0", paid="-1") + "\n" + one(article="Brot", quantity="0", paid="-1") + "\n",
        head + "\n" + one(store=" Filiale : Süd ", till="", number="", article="  STRASSE ") + "\n"
        + one(store="Filiale : Süd", till="", number="", article="straße") + "\n",
    ]
    rng = random.Random(12)
    articles = ["Brot", "brot ", "Milch", "Äpfel", "äpfel", "Straße", "STRASSE", "CUMULUS BON 5.-", "Depot", "İce", "ß"]
    for _ in range(120):
        rows = []
        receipts = [(f"{rng.randrange(1, 29):02}.{rng.randrange(1, 13):02}.2026",
                     f"{rng.randrange(24):02}:{rng.randrange(60):02}:{rng.randrange(60):02}",
                     rng.choice(["Filiale Muster", "Beispiel Markt"]), str(rng.randrange(300)), str(rng.randrange(999)))
                    for _ in range(rng.randrange(1, 5))]
        for _ in range(rng.randrange(1, 40)):
            day, clock, store, till, number = rng.choice(receipts)
            amount = rng.choice([
                f"{rng.randrange(-500, 2000) / 100:.2f}", f"{rng.randrange(-5000, 20000) / 1000:.3f}", "0.10", "0.20",
                "-0.30", "1.95", "-1.95", "0.005", "-5.00",
            ])
            rows.append(one(day=day, clock=clock, store=store, till=till, number=number,
                            article=rng.choice(articles), quantity=rng.choice(["1", "2", "-1", "0", "0.5"]),
                            paid=amount))
        texts.append(head + "\n" + "\n".join(rows) + "\n")
    cases = []
    for text in texts:
        case = {"text": text, "is_migros": migros_csv.is_migros(text)}
        try:
            found = migros_csv.receipts(text)
            case["receipts"] = []
            for r in found:
                try:
                    utc = migros_import.to_utc(r).strftime("%Y-%m-%d %H:%M:%S")
                except OverflowError:
                    utc = None
                case["receipts"].append({
                    "key": r.key, "when": r.when.strftime("%Y-%m-%d %H:%M:%S"), "utc": utc, "store": r.store,
                    "till": r.till, "number": r.number, "lines": [[line.name, line.amount] for line in r.lines],
                    "total": r.total, "prefix": migros_import.converter_prefix(r),
                })
        except HTTPException as error:
            case["detail"] = error.detail
        except Exception as error:  # noqa: BLE001 - what Python answers with a 500
            case["fails"] = type(error).__name__
        cases.append(case)
    return {"files": cases}


# What an import writes, as SQLite holds it; the Go test asks the same
MIGROS_DUMP = {
    "bookings": (
        "SELECT quote(CASE WHEN length(id) < 8 THEN id END) || '|' || quote(account_id) || '|' || quote(category_id) "
        "|| '|' || quote(amount) || '|' || quote(date) || '|' || quote(description) || '|' || quote(member_id) || '|' "
        "|| quote(split_id) || '|' || quote(split_shares) || '|' || quote(asset_id) || '|' || quote(asset_purchase) "
        "|| '|' || quote(reference) || '|' || quote(receipt_expected) || '|' || quote(difference) || '|' "
        "|| quote(difference_accepted) FROM transactions ORDER BY 1"
    ),
    "items": (
        "SELECT quote(t.reference) || '|' || quote(t.date) || '|' || quote(i.position) || '|' || quote(i.name) || '|' "
        "|| quote(i.amount) || '|' || quote(i.category_id) || '|' || quote(i.person_id) || '|' || quote((SELECT "
        "group_concat(tag_id) FROM (SELECT tag_id FROM transaction_item_tags WHERE item_id = i.id ORDER BY tag_id))) "
        "FROM transaction_items i JOIN transactions t ON t.id = i.transaction_id ORDER BY 1"
    ),
    "suggestions": (
        "SELECT quote(name) || '|' || quote(name_key) || '|' || quote(category_id) || '|' || quote((SELECT "
        "group_concat(tag_id) FROM (SELECT tag_id FROM article_rule_suggestion_tags WHERE suggestion_id = s.id "
        "ORDER BY tag_id))) FROM article_rule_suggestions s ORDER BY 1"
    ),
}


@table("migros/testdata/imports.json")
def migros_imports():
    """Previews and imports of a family set up with the statements the Go test runs too, and every row they write."""
    import io

    from app import migros_csv, migros_import

    setup = [f"DELETE FROM {name}" for name in ("categories", "tags", "users", "accounts", "splits")]
    for uid, name, role, allowance in (
        ("u1", "mum", "PARENT", 1), ("u2", "dad", "PARENT", 1), ("u3", "teen", "CHILD", 1), ("u4", "oma", "PARENT", 1),
    ):
        setup.append("INSERT INTO users (id, username, role, has_allowance, privacy_enabled, is_active) "
                     f"VALUES ('{uid}', '{name}', '{role}', {allowance}, 0, 1)")
    setup.append("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('s1', 'u2', 'u1', 'EDIT')")
    setup.append("INSERT INTO shares (id, owner_id, grantee_id, level) VALUES ('s2', 'u4', 'u1', 'VIEW')")
    for aid, owner, name, kind in (
        ("a1", "u2", "Dad Bank", "BANK"), ("a2", "u1", "Bar", "CASH"), ("a3", "u1", "Bank", "BANK"),
        ("a4", "u4", "Oma", "BANK"), ("a5", "u3", "Teen", "BANK"),
    ):
        setup.append(f"INSERT INTO accounts (id, user_id, name, type) VALUES ('{aid}', '{owner}', '{name}', '{kind}')")
    for cid, name, kind, system, default in (
        ("c1", "Lebensmittel", "EXPENSE", None, "GROCERIES"), ("c2", "Gesundheit", "EXPENSE", None, "HEALTHCARE"),
        ("c3", "Unsorted", "EXPENSE", "UNSORTED", None), ("c4", "Haushalt", "EXPENSE", None, None),
        ("c5", "Lohn", "INCOME", None, None),
    ):
        quoted_or_null = [f"'{v}'" if v else "NULL" for v in (system, default)]
        setup.append("INSERT INTO categories (id, name, type, is_global, system_key, default_key) "
                     f"VALUES ('{cid}', '{name}', '{kind}', 1, {', '.join(quoted_or_null)})")
    setup += [f"INSERT INTO tags (id, name) VALUES ('{t}', '{n}')" for t, n in (("t1", "Velo"), ("t2", "Kinder"))]
    setup += [
        "INSERT INTO article_rules (id, name, name_key, category_id, created_at) "
        "VALUES ('r1', 'Seife', 'seife', 'c4', '2026-01-01 00:00:00.000000')",
        "INSERT INTO article_rule_tags (rule_id, tag_id) VALUES ('r1', 't1')",
        "INSERT INTO article_rule_tags (rule_id, tag_id) VALUES ('r1', 't2')",
        "INSERT INTO article_rule_suggestions (id, name, name_key, category_id, created_at, updated_at) VALUES "
        "('g1', 'Milch', 'milch', 'c4', '2026-01-01 00:00:00.000000', '2026-01-01 00:00:00.000000')",
    ]

    def booking(tid, account, cents, day, description="Zahlung", reference=None, category="c3"):
        ref = f"'{reference}'" if reference else "NULL"
        setup.append(
            "INSERT INTO transactions (id, account_id, category_id, amount, date, description, reference, "
            "split_shares, receipt_expected, difference_accepted, asset_purchase) VALUES "
            f"('{tid}', '{account}', '{category}', {cents}, '{day} 10:00:00.000000', '{description}', {ref}, "
            "'null', 1, 0, 0)")

    def bank_line(rid, tid, account, cents, day):
        setup.append(
            "INSERT INTO bank_rows (id, account_id, transaction_id, booked_on, text, amount, reference, imported_at) "
            f"VALUES ('{rid}', '{account}', '{tid}', '{day}', 'Einkauf', {cents}, 'bank:{rid}', "
            "'2026-10-01 00:00:00.000000')")

    # Payments: exact and near amounts on three accounts, one too early, one money in
    for tid, account, cents, day in (
        ("p1", "a3", -1240, "2026-09-13"), ("p2", "a1", -1240, "2026-09-15"), ("p3", "a3", -1300, "2026-09-12"),
        ("p4", "a4", -1240, "2026-09-12"), ("p5", "a3", -1240, "2026-09-08"), ("p6", "a2", 1240, "2026-09-13"),
        ("p7", "a1", -705, "2026-03-30"), ("p8", "a3", -2000, "2026-10-30"),
    ):
        booking(tid, account, cents, day)
        bank_line(f"b{tid}", tid, account, cents, day)
    booking("m1", "a3", -900, "2026-08-02", "MIGROS getippt", category="c1")
    setup.append("INSERT INTO transaction_items (id, transaction_id, position, name, amount, category_id) "
                 "VALUES ('i1', 'm1', 0, 'Einkauf', 900, 'c1')")
    booking("k1", "a3", -700, "2026-07-05", reference="migros:2026-07-05:Filiale Muster:270:9:Groceries:")

    def row(day, clock, article, paid, quantity="1", number="133", store="Filiale Muster"):
        return ";".join((day, clock, store, "270", number, article, quantity, "0.00", paid))

    first = [
        row("12.09.2026", "11:35:25", "Brot", "3.50"), row("12.09.2026", "11:35:25", "Zahnpasta", "6.95"),
        row("12.09.2026", "11:35:25", "Karotten", "1.95"),
    ]
    rows = first + [
        # Two categories with the same total, and a voucher: the first of them takes it
        row("29.03.2026", "02:30:00", "Seife", "0.10", number="1"),
        row("29.03.2026", "02:30:00", "Seife", "0.20", number="1"),
        row("29.03.2026", "02:30:00", "Milch", "0.30", number="1"),
        row("29.03.2026", "02:30:00", "Brot", "7.00", number="1"),
        row("29.03.2026", "02:30:00", "CUMULUS BON", "-0.55", "0", number="1"),
        row("25.10.2026", "02:30:00", "Milch", "10.00", number="2"),
        row("25.10.2026", "02:30:00", "Brot", "10.00", number="2"),
        row("25.10.2026", "02:30:00", "BON 1", "-0.005", "0", number="2"),
        # Possibly booked, imported by the converter, nothing to pay, and one booked as the rule says
        row("02.08.2026", "09:00:00", "Brot", "9.00", number="3"),
        row("05.07.2026", "09:00:00", "Brot", "7.00", number="9"),
        row("06.07.2026", "09:00:00", "BON", "-5.00", "0", number="4"),
        row("07.07.2026", "00:30:00", "seife ", "2.20", number="5"),
        row("07.07.2026", "00:30:00", "Gratis", "0.001", number="5"),
    ]
    text = "\n".join([migros_csv.HEADER, *rows]) + "\n"
    changed = {
        "articles": {
            "brot": {"category_id": "c2", "tag_ids": ["t2", "t1", "t2"], "source": "change"},
            "zahnpasta": {"category_id": "c2", "tag_ids": [], "source": "ai"},
            "milch": {"category_id": "c4", "tag_ids": None, "source": "change"},
            "seife": {"category_id": "c2", "tag_ids": [], "source": "ai"},
            "karotten": {"category_id": "c5", "source": "fallback"},
        },
        "receipts": {
            "migros:12.09.2026:11:35:25:Filiale Muster:270:133": {"payment": "p2"},
            "migros:25.10.2026:02:30:00:Filiale Muster:270:2": {"payment": "new", "account_id": "a2"},
            "migros:02.08.2026:09:00:00:Filiale Muster:270:3": {"include": 1},
            "migros:06.07.2026:09:00:00:Filiale Muster:270:4": {"include": True},
        },
    }

    @contextmanager
    def family():
        engine = create_engine("sqlite://")
        models.Base.metadata.create_all(engine)
        with Session(engine) as db:
            for statement in setup:
                db.connection().exec_driver_sql(statement)
            db.commit()
            yield db

    # Choices and files a person wouldn't send: what is refused, what fails, what is taken as it is. Not here: choices
    # nested 100,000 deep, which Python refuses or fails on by the size of the machine's stack
    key = "migros:12.09.2026:11:35:25:Filiale Muster:270:133"
    plain = "\n".join([migros_csv.HEADER, *first]) + "\n"

    def article(**choice):
        return {"articles": {"brot": {"source": "change", "category_id": "c2", **choice}}}

    def receipt(**choice):
        return {"receipts": {key: choice}}

    odd = [(plain, choices) for choices in (
        "  ", "x", "[]", "5", "{", "\ufeff{}", '{"articles": null}', '{"receipts": []}', '{"articles": []}',
        '{"articles": 0, "receipts": {}}', '{"other": 1}',
    )]
    odd += [(plain, json.dumps(choices)) for choices in (
        article(category_id="c5"), article(category_id=None), article(category_id=5), article(category_id=["c2"]),
        article(category_id={}), article(tag_ids="t1"), article(tag_ids=""), article(tag_ids=5), article(tag_ids=0),
        article(tag_ids=True), article(tag_ids=False), article(tag_ids=["nope"]), article(tag_ids=[5]),
        article(tag_ids=[None]), article(tag_ids=[["t1"]]), article(tag_ids={"t2": 1, "t1": 2}),
        article(tag_ids={"x": 1}), article(tag_ids=["nope", {}]), article(source="rule", category_id="nope"),
        article(source=["change"]), {"articles": {"brot": 5}}, {"articles": {"nichts": {"source": "change"}}},
        receipt(include=False), receipt(include=0), receipt(include="false"), receipt(include=[]),
        receipt(include=None), receipt(account_id="nope"), receipt(account_id="a4"), receipt(account_id="a5"),
        receipt(account_id=5), receipt(account_id=True), receipt(account_id=1.5), receipt(account_id=["a3"]),
        receipt(account_id={"a": 1}), receipt(account_id=0), receipt(account_id=""), receipt(account_id="a2"),
        receipt(payment="new"), receipt(payment="nope"), receipt(payment=5), receipt(payment=["p2"]),
        receipt(payment=0), receipt(payment="p6"), receipt(payment="p5"), receipt(payment="p4"),
        receipt(payment="p1", include=False), receipt(payment="nope", include=False), {"receipts": {key: 5}},
        {"receipts": {key: 0}}, {"receipts": {key: "x"}}, {"receipts": {"unknown": 5}},
    )]
    header = migros_csv.HEADER + "\n"
    line = "12.09.2026;11:35:25;Filiale Muster;270;133;{};1;0.00;{}\n"
    odd += [(text, "") for text in (
        header + line.format("x" * 120, "1.00"), header + line.format("x" * 121, "1.00"),
        header + line.format("", "1.00"), header + line.format("Brot", "0.00"), header,
        header + line.format("Brot", "1e400"), "nichts", header + line.format("a\rb", "1.00"),
        header + "31.12.9999;23:00:00;F;1;1;Brot;1;0;1\n", header + "01.01.0001;00:10:00;F;1;1;Brot;1;0;1\n",
    )]

    def outcome(action, text, choices):
        with family() as db:
            user = db.get(models.User, "u1")
            upload = SimpleNamespace(file=io.BytesIO(text.encode()))
            try:
                if action == "preview":
                    answer = migros_import.preview_migros(upload, choices, "", user, db)
                else:
                    answer = migros_import.run_migros(upload, choices, user, db)
                # As FastAPI writes it
                json.dumps(answer, allow_nan=False, ensure_ascii=False).encode()
            except HTTPException as error:
                return {"status": error.status_code, "detail": error.detail}
            except Exception as error:  # noqa: BLE001 - what Python answers with a 500
                return {"status": 500, "fails": type(error).__name__}
            tables = [r[0] for r in db.connection().exec_driver_sql(MIGROS_DUMP["bookings"])]
            items = [r[0] for r in db.connection().exec_driver_sql(MIGROS_DUMP["items"])]
            return {"status": 200, "answer": answer, "bookings": tables, "items": items}

    cases = [
        {"action": action, "text": text, "choices": choices, **outcome(action, text, choices)}
        for text, choices in odd
        for action in ("preview", "import")
    ]

    steps = []
    with family() as db:
        user = db.get(models.User, "u1")

        def upload():
            return SimpleNamespace(file=io.BytesIO(text.encode()))

        for action, choices in (
            ("preview", ""), ("preview", json.dumps(changed)), ("import", json.dumps(changed)), ("preview", ""),
            ("import", ""),
        ):
            if action == "preview":
                answer = migros_import.preview_migros(upload(), choices, "", user, db)
            else:
                answer = migros_import.run_migros(upload(), choices, user, db)
            tables = {
                name: [r[0] for r in db.connection().exec_driver_sql(query)] for name, query in MIGROS_DUMP.items()
            }
            db.commit()
            steps.append({"action": action, "choices": choices, "answer": answer, "tables": tables})
    return {"setup": setup, "queries": [MIGROS_DUMP], "file": [text], "steps": steps, "odd": cases}


def main(wanted):
    if wanted == ["--list"]:
        print("\n".join(TABLES))
        return
    unknown = [name for name in wanted if name not in TABLES]
    if unknown:
        sys.exit(f"unknown table {', '.join(unknown)}; there are: {', '.join(TABLES)}")
    for name in wanted or TABLES:
        write(name)
        print(f"wrote backend-go/internal/{TABLES[name][0]}")


if __name__ == "__main__":
    main(sys.argv[1:])
