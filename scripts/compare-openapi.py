#!/usr/bin/env python3
"""Compares the API descriptions (/openapi.json) of both backends: paths, methods, parameters, request bodies and, where
Python declares one, the answers' field names and types. The frontend has no types generated from them, so this is the
comparison of the API's shapes; the answers Python leaves undescribed are compared by value in contract-check.sh.

    scripts/compare-openapi.py                      builds both images, starts them, compares (needs Docker)
    scripts/compare-openapi.py PYTHON.json GO.json  compares two saved descriptions
    PY_IMAGE, GO_IMAGE: images to use instead of building them

Printed in groups: "shape" (names, types, required, nullable, parameters), "limits" (minimum, maxLength, pattern,
default: what a description says, not what a backend checks) and the answers only Go describes. Exit 3 if "shape"
has a line.
"""

import json
import os
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LIMITS = ("minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "minLength", "maxLength", "maxItems",
          "minItems", "pattern", "default")
# Differences of the descriptions alone: contract_session.py sends both and gets equal answers
KNOWN = {
    "POST /api/v1/settlements body.date: may be null: True / False",
    "POST /api/v1/transactions body.date: may be null: True / False",
}


def fetch(image, name, folder):
    subprocess.run(["docker", "run", "-d", "--name", name, "--user", f"{os.getuid()}:{os.getgid()}",
                    "-p", "127.0.0.1::8000", "-v", f"{folder}:/data", "-e", "DATABASE_URL=sqlite:////data/budget.db",
                    image], check=True, capture_output=True)
    try:
        port = subprocess.run(["docker", "port", name, "8000"], check=True, capture_output=True, text=True).stdout
        port = port.split()[0].rsplit(":", 1)[1]
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        for _ in range(300):
            try:
                with opener.open(f"http://127.0.0.1:{port}/openapi.json", timeout=5) as answer:
                    return json.load(answer)
            except OSError:
                time.sleep(0.2)
        raise SystemExit(f"{name} does not answer")
    finally:
        subprocess.run(["docker", "rm", "-f", name], capture_output=True)


def described():
    built = []
    found = []
    try:
        for kind, context in (("python", "backend"), ("go", "backend-go")):
            image = os.environ.get("PY_IMAGE" if kind == "python" else "GO_IMAGE")
            if not image:
                image = f"budget-openapi-{os.getpid()}-{kind}"
                subprocess.run(["docker", "build", "-q", "-t", image, ROOT / context], check=True, capture_output=True)
                built.append(image)
            with tempfile.TemporaryDirectory() as folder:
                found.append(fetch(image, f"budget-openapi-{os.getpid()}-{kind}", folder))
    finally:
        if built:
            subprocess.run(["docker", "rmi", *built], capture_output=True)
    return found


def shape(spec, schema, seen=()):
    """A schema as plain data: $ref resolved, "or null" as one flag."""
    if not schema:
        return {"type": "any"}
    if "$ref" in schema:
        name = schema["$ref"].rsplit("/", 1)[1]
        if name in seen:
            return {"type": "recursive"}
        return shape(spec, spec["components"]["schemas"][name], (*seen, name))
    nullable = bool(schema.get("nullable"))
    for word in ("anyOf", "oneOf"):
        if word in schema:
            options = [o for o in schema[word] if o.get("type") != "null"]
            nullable = nullable or len(options) != len(schema[word])
            if len(options) == 1:
                inner = shape(spec, options[0], seen)
                inner["nullable"] = inner.get("nullable") or nullable
                inner.update({k: schema[k] for k in LIMITS if k in schema})
                return inner
            return {"type": "one of", "options": [shape(spec, o, seen) for o in options], "nullable": nullable}
    kind = schema.get("type", "object" if "properties" in schema else "any")
    if isinstance(kind, list):
        nullable = nullable or "null" in kind
        kind = next((k for k in kind if k != "null"), "null")
    out = {"type": kind, "nullable": nullable}
    out.update({k: schema[k] for k in LIMITS if k in schema})
    for key in ("enum", "format"):
        if key in schema:
            out[key] = sorted(schema[key], key=str) if key == "enum" else schema[key]
    if "const" in schema:
        out["enum"] = [schema["const"]]
    if "contentMediaType" in schema:
        out["format"] = "binary"
    if "properties" in schema:
        out["properties"] = {k: shape(spec, v, seen) for k, v in schema["properties"].items() if k != "$schema"}
        out["required"] = sorted(set(schema.get("required", [])))
    if "items" in schema:
        out["items"] = shape(spec, schema["items"], seen)
    extra = schema.get("additionalProperties")
    if isinstance(extra, dict):
        out["values"] = shape(spec, extra, seen)
    elif extra is False:
        out["closed"] = True
    return out


def walk(where, p, g, shapes, limits, request, loose):
    """loose: what Python declares only as a plain dict or list and Go doesn't declare at all."""
    if p["type"] == "any":
        return
    if g["type"] == "any" and not bare_of(p):
        shapes.append(f"{where}: type {p['type']} / any")
        return
    if g["type"] == "any":
        loose.append(f"{where}: {p['type']}")
        return
    if p["type"] == "object" and "properties" not in p and "values" not in p:
        return  # a dict of anything in Python: whatever Go says about its fields is more
    if p["type"] != g["type"]:
        shapes.append(f"{where}: type {p['type']} / {g['type']}")
        return
    if p.get("nullable", False) != g.get("nullable", False):
        shapes.append(f"{where}: may be null: {p.get('nullable', False)} / {g.get('nullable', False)}")
    for key in ("enum", "format"):
        if p.get(key) != g.get(key):
            (shapes if key == "enum" else limits).append(f"{where}: {key} {p.get(key)} / {g.get(key)}")
    for key in LIMITS:
        if p.get(key) != g.get(key):
            limits.append(f"{where}: {key} {p.get(key)!r} / {g.get(key)!r}")
    if request and bool(p.get("closed")) != bool(g.get("closed")):
        limits.append(f"{where}: unknown keys refused: {bool(p.get('closed'))} / {bool(g.get('closed'))}")
    a, b = p.get("properties"), g.get("properties")
    if a is None and "values" in p and b is not None:
        a = {name: p["values"] for name in b}  # a dict of one kind of value in Python, its keys spelled out in Go
        p = {**p, "properties": a, "required": sorted(a), "values": None}
        g = {**g, "required": sorted(b)}
    if a is not None or b is not None:
        a, b = a or {}, b or {}
        for name in sorted(a.keys() - b.keys()):
            shapes.append(f"{where}.{name}: only Python")
        for name in sorted(b.keys() - a.keys()):
            shapes.append(f"{where}.{name}: only Go")
        required_p, required_g = set(p.get("required", [])), set(g.get("required", []))
        for name in sorted(a.keys() & b.keys()):
            if (name in required_p) != (name in required_g):
                text = f"{where}.{name}: required {name in required_p} / {name in required_g}"
                # An answer field with a default is optional to pydantic and always sent: not a shape of its own
                (shapes if request else limits).append(text)
            walk(f"{where}.{name}", a[name], b[name], shapes, limits, request, loose)
    for key in ("items", "values"):
        if p.get(key) or (key in g and key == "items"):
            walk(f"{where}[{key}]", p.get(key) or {"type": "any"}, g.get(key) or {"type": "any"}, shapes, limits,
                 request, loose)


def bare_of(p):
    """Whether Python declares nothing inside: dict, list, or a dict or list of those."""
    if p["type"] == "object":
        return "properties" not in p and bare_of(p.get("values") or {"type": "any"})
    if p["type"] == "array":
        return bare_of(p.get("items") or {"type": "any"})
    return p["type"] == "any"


def operations(spec):
    return {(method.upper(), path): op for path, methods in spec["paths"].items() for method, op in methods.items()}


def main():
    if len(sys.argv) == 3:
        python, go = (json.loads(Path(name).read_text()) for name in sys.argv[1:])
    else:
        python, go = described()
    a, b = operations(python), operations(go)
    shapes, limits, extra, loose, bare = [], [], [], [], 0
    for key in sorted(a.keys() - b.keys()):
        shapes.append(f"{' '.join(key)}: only Python")
    for key in sorted(b.keys() - a.keys()):
        shapes.append(f"{' '.join(key)}: only Go")
    for key in sorted(a.keys() & b.keys()):
        where = " ".join(key)
        p, g = a[key], b[key]
        params = [{(x["in"], x["name"].lower()): x for x in op.get("parameters", [])} for op in (p, g)]
        for name in sorted(params[0].keys() | params[1].keys()):
            x, y = (side.get(name) for side in params)
            label = f"{where} {name[0]} parameter {name[1]}"
            if x is None or y is None:
                shapes.append(f"{label}: only {'Go' if x is None else 'Python'}")
                continue
            if x.get("required", False) != y.get("required", False):
                shapes.append(f"{label}: required {x.get('required', False)} / {y.get('required', False)}")
            first, second = shape(python, x.get("schema")), shape(go, y.get("schema"))
            if name[0] == "query":
                # A query value is never "null": an optional one is left away, and only Python writes "or null"
                first["nullable"] = second["nullable"] = False
            walk(label, first, second, shapes, limits, True, loose)
        bodies = [op.get("requestBody", {}) for op in (p, g)]
        kinds = [sorted(body.get("content", {})) for body in bodies]
        if kinds[0] != kinds[1]:
            shapes.append(f"{where} body: {kinds[0]} / {kinds[1]}")
        if all(kinds) and bodies[0].get("required", False) != bodies[1].get("required", False):
            shapes.append(f"{where} body required: {bodies[0].get('required', False)} / "
                          f"{bodies[1].get('required', False)}")
        for kind in set(kinds[0]) & set(kinds[1]):
            walk(f"{where} body", shape(python, bodies[0]["content"][kind].get("schema")),
                 shape(go, bodies[1]["content"][kind].get("schema")), shapes, limits, True, loose)
        answers = []
        for spec, op in ((python, p), (go, g)):
            code = next((c for c in sorted(op["responses"]) if c.startswith("2")), None)
            content = op["responses"].get(code, {}).get("content", {})
            answers.append((code, shape(spec, content.get("application/json", {}).get("schema"))))
        if answers[0][0] != answers[1][0]:
            shapes.append(f"{where}: success status {answers[0][0]} / {answers[1][0]}")
        if answers[0][1]["type"] == "any":
            bare += 1
            if answers[1][1]["type"] != "any":
                extra.append(f"{where}: {answers[1][1]['type']}")
        else:
            walk(f"{where} answer", answers[0][1], answers[1][1], shapes, limits, False, loose)
    for line in [s for s in shapes if s in KNOWN]:
        shapes.remove(line)
    print(f"operations: Python {len(a)}, Go {len(b)}; answers Python leaves undescribed: {bare}")
    for title, lines in (("shape", shapes), ("limits and defaults", limits), ("answers only Go describes", extra),
                         ("plain dict or list in Python, not described in Go", loose),
                         ("known, checked by request in contract-check.sh", sorted(KNOWN))):
        print(f"== {title}: {len(lines)}")
        for line in lines:
            print("  " + line)
    sys.exit(3 if shapes else 0)


if __name__ == "__main__":
    main()
