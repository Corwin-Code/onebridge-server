"""Configuration and durable spending limits for a single authorized SG route."""
import hashlib
import json
import os
import re
import sqlite3
from datetime import datetime
from urllib.parse import urlsplit

from native_protocol import CASES

LABEL = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}\Z")


def digest(value):
    return hashlib.sha256(value.encode()).hexdigest()


def configuration(condition, name):
    if not condition:
        raise ValueError(name)


def origin_only(value):
    configuration(isinstance(value, str) and value.isascii() and all(32 < ord(c) < 127 for c in value),
                  "invalid HTTPS origin")
    parts = urlsplit(value)
    configuration(parts.scheme == "https" and parts.hostname and not parts.username and not parts.password
                  and not parts.query and not parts.fragment and parts.path in ("", "/")
                  and re.fullmatch(r"[a-zA-Z0-9.-]+(?::[0-9]+)?", parts.netloc)
                  and (parts.port is None or parts.port > 0), "invalid HTTPS origin")
    return "https://" + parts.netloc.lower()


def auth_scheme(protocol, budget):
    scheme = budget.get("auth_scheme", "x-api-key" if protocol == "messages" else "bearer")
    configuration(scheme == "bearer" or protocol == "messages" and scheme == "x-api-key", "invalid route auth scheme")
    return scheme


def check_budget(budget, args, now):
    configuration(isinstance(budget, dict), "budget must be a JSON object")
    for field in ("budget_id", "charge_unit", "tariff_version", "sg_egress_ref", "hard_limit_ref", "group", "model"):
        configuration(isinstance(budget.get(field), str) and LABEL.fullmatch(budget[field]), "invalid " + field)
    configuration(budget.get("leg") == args.leg and budget.get("protocol") == args.protocol, "budget route mismatch")
    auth_scheme(args.protocol, budget)
    allowed = budget.get("allowed_cases")
    configuration(isinstance(allowed, list) and args.case in allowed and all(c in CASES for c in allowed),
                  "case outside budget")
    configuration(re.fullmatch(r"[0-9a-f]{64}", budget.get("key_sha256", "")), "missing credential binding")
    configuration(type(budget.get("unit_scale")) is int and 0 <= budget["unit_scale"] <= 12, "invalid unit_scale")
    for field in ("total_units", "per_request_units", "max_requests"):
        value = budget.get(field)
        configuration(type(value) is int and 0 < value < 2**63, "invalid " + field)
    origin = origin_only(budget["origin"])
    configuration(isinstance(budget.get("expires_at"), str), "invalid expiry")
    expires = datetime.fromisoformat(budget["expires_at"].replace("Z", "+00:00"))
    configuration(expires.tzinfo is not None and expires > now, "expired budget")
    count = CASES[args.case]
    configuration(args.max_requests >= count and budget["max_requests"] >= count
                  and count * budget["per_request_units"] <= budget["total_units"], "case exceeds budget")
    return origin, expires


def open_journal(folder):
    configuration(folder.stat().st_mode & 0o077 == 0, "budget directory must be private")
    path = folder / "probe-spend.sqlite3"
    fd = os.open(path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    os.close(fd)
    configuration(path.stat().st_mode & 0o077 == 0, "journal must be private")
    db = sqlite3.connect(path, isolation_level=None)
    db.execute("CREATE TABLE IF NOT EXISTS budgets (id TEXT PRIMARY KEY, digest TEXT NOT NULL, slots INTEGER NOT NULL)")
    db.execute("""CREATE TABLE IF NOT EXISTS attempts
               (id TEXT PRIMARY KEY, budget_id TEXT NOT NULL, status TEXT NOT NULL, evidence TEXT)""")
    return db


def reserve_case(db, budget, run_id, count):
    """Reserve every possible paid POST under a single write lock, including the second tool turn."""
    signature = digest(json.dumps(budget, sort_keys=True, separators=(",", ":")))
    ident = budget["budget_id"]
    db.execute("BEGIN IMMEDIATE")
    try:
        db.execute("INSERT OR IGNORE INTO budgets VALUES (?, ?, 0)", (ident, signature))
        saved, slots = db.execute("SELECT digest, slots FROM budgets WHERE id=?", (ident,)).fetchone()
        configuration(saved == signature, "budget id reused with modified terms")
        slots += count
        configuration(slots <= budget["max_requests"] and slots * budget["per_request_units"] <= budget["total_units"],
                      "aggregate budget exhausted")
        db.execute("UPDATE budgets SET slots=? WHERE id=?", (slots, ident))
        db.executemany("INSERT INTO attempts VALUES (?, ?, 'reserved', NULL)",
                       [(f"{run_id}-{n}", ident) for n in range(1, count + 1)])
        db.commit()
    except BaseException:
        db.rollback()
        raise


def route_credentials(args, budget, origin, environ):
    prefix = f"OB_{args.leg.upper()}_{args.protocol.upper()}"
    key = environ.get(prefix + "_KEY", "")
    configuration(origin_only(environ.get(prefix + "_ORIGIN", "")) == origin
                  and environ.get(prefix + "_MODEL") == budget["model"], "destination does not match budget")
    configuration(key and key.isascii() and not any(ch.isspace() or ord(ch) < 33 or ord(ch) == 127 for ch in key)
                  and digest(key) == budget["key_sha256"], "credential does not match route")
    return key
