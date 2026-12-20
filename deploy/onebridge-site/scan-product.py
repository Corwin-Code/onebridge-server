"""Scan the bytes that are actually shipped to users, including compiled scripts and paths."""
import argparse
import re
import sys
from pathlib import Path

CONTENT = {".html", ".js", ".mjs", ".css", ".json", ".svg", ".xml", ".txt", ".map"}
PATTERNS = {
    "retired brand": re.compile(r"sub2api|cc[- ]?switch|supergpt|柠唯科技|dl\.ccswitch\.io", re.I),
    "public diagnostic": re.compile(r"探针|free live ping", re.I),
    "public trial amount": re.compile(r"(?<![\w.])[35]\.00(?![\w.])"),
    "retired tool in product copy": re.compile(r"(?<=>)\s*Cursor\s*(?=<)|(?:Claude Code|Codex|WorkBuddy)\s*[/·、,&]\s*Cursor\b|\bCursor IDE\b"),
}

PUBLIC_WORDS = re.compile(
    r"上游|分组|采购|倍率|开通线路|第三方供应商|冻结中|待结算|参考价|预告价|简洁版|专业版|外观设置页"
    r"|满\s*¥500|¥(?:10|20)\s*起充|One Bridge|v0\.1\.0-alpha\.1"
)

# Match release labels in copy, not SVG path coordinates, framework banners,
# provider URL segments or minifier-generated variable names.
INTERNAL_LABEL = re.compile(
    r"(?:阶段\s*|版本\s*|[Ss]tage\s*|[>\"'“])(?:4C|v4|v7|v8)(?=[\s<\"'”·，。]|$)"
)

# Check first-party pages and UI scripts, excluding packaged library
# metadata, license notices and the separate gateway client code.
OBSOLETE_UI = re.compile(
    r"10⁻⁸|不可变账本|锁定价目版本|0600 权限|/v1/(?:messages|responses)"
    r"|Time / ID|Tool / Model|In / Cache Read / Out|\b(?:Cost|Tariff|Version)\b"
    r"|Model / Input|cdn\.tailwindcss\.com|<input\b[^>]*\btype=[\"']checkbox[\"']"
)

def scan(root):
    count = 0
    if not root.is_dir():
        raise ValueError(f"Build directory missing: {root}")
    for f in sorted(root.rglob("*")):
        if not f.is_file():
            continue
        relative = f.relative_to(root).as_posix()
        for rule in ("retired brand", "public diagnostic"):
            if PATTERNS[rule].search(relative):
                raise ValueError(f"{rule} in path: {relative}")
        if f.suffix not in CONTENT:
            continue
        count += 1
        text = f.read_text(encoding="utf-8")
        if (f.suffix == ".html" or
                (relative.startswith("site-assets/") and f.suffix == ".js" and
                 f.name not in {"chart.js", "lucide.js"})):
            if OBSOLETE_UI.search(text):
                raise ValueError(f"obsolete product copy or controls in {relative}")
        if "Deployment and Operation Compliance Acknowledgment" in text or "ADMIN_COMPLIANCE_ACK_REQUIRED" in text:
            raise ValueError(f"self-hosted console gate in {relative}")
        # Privileged Vue resources have separate entry points. The ordinary console
        # renderer, website, desktop and shared Vue chunks must all pass this check.
        privileged = relative.startswith("assets/") and re.match(
            r"(?:admin-locale-(?:zh|en)|SettingsView)-[A-Za-z0-9_-]+\.js$", f.name)
        if not privileged and (PUBLIC_WORDS.search(text) or INTERNAL_LABEL.search(text)):
            raise ValueError(f"internal operating terminology in {relative}")
        for name, pattern in PATTERNS.items():
            if pattern.search(text):
                raise ValueError(f"{name} in {relative}")
    if not count:
        raise ValueError(f"Empty build directory: {root}")
    return count

if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directories", type=Path, nargs="+")
    try:
        for folder in parser.parse_args().directories:
            print(f"{folder.name}: {scan(folder)} public text assets passed")
    except (ValueError, OSError) as e:
        sys.exit(str(e))
