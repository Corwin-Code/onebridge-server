"""Validate built files or both public origins. Only public, read-only GET requests."""
import argparse
import hashlib
import http.client
import json
import re
import ssl
import struct
import sys
import xml.etree.ElementTree as ET
from html.parser import HTMLParser
from pathlib import Path

APEX = "onebridge.site"
API = "api.onebridge.site"
PAGES = {"/": "index", "/privacy": "privacy", "/terms": "terms", "/downloads": "downloads", "/guide": "guide", "/pricing": "pricing"}
MIMES = {
    "/sitemap.xml": "application/xml; charset=utf-8",
    "/robots.txt": "text/plain; charset=utf-8",
    "/brand.svg": "image/svg+xml",
    "/og-cover.png": "image/png",
}
BLOCKED = re.compile(r"sub2api|cc-switch|supergpt|\bkiro\b|\bccmax\b|(?<![\d.])[35]\.00(?!\d)|免费连通探针|free live ping", re.I)


IMPLEMENTATION_COPY = re.compile(
    r"10⁻⁸|10\^-8|\b0600\b|tariff_v1\.2|/v1/(messages|responses)|不可变|immutable|ε\s*=\s*0", re.I
)


def require(condition, message):
    if not condition:
        raise ValueError(message)


class Metadata(HTMLParser):
    def __init__(self):
        super().__init__()
        self.nodes = []

    def handle_starttag(self, tag, attrs):
        self.nodes.append((tag, dict(attrs)))

    def attributes(self, tag, **match):
        return [a for t, a in self.nodes if t == tag and all(a.get(k) == v for k, v in match.items())]


def inspect_html(body, path, lang):
    html = body.decode("utf-8")
    require(not IMPLEMENTATION_COPY.search(html), f"{path} {lang} contains internal implementation copy")
    require(not BLOCKED.search(html), f"{path} contains an excluded term")
    require(not re.search(r'>\s*undefined\s*<', html), f"{path} {lang} has a missing translation")
    doc = Metadata()
    doc.feed(html)
    url = "https://" + APEX + path
    require(doc.attributes("html", lang=lang), f"{path} locale")
    require([x.get("href") for x in doc.attributes("link", rel="canonical")] == [url], f"{path} canonical")
    require({x.get("hreflang") for x in doc.attributes("link", rel="alternate")} == {"zh-CN", "en", "x-default"}, f"{path} alternate")
    for prop, expected in (("og:url", url), ("og:image", "https://onebridge.site/og-cover.png")):
        require(doc.attributes("meta", property=prop, content=expected), f"{path} {prop}")
    for prop in ("og:title", "og:description"):
        require(doc.attributes("meta", property=prop)[0].get("content"), f"{path} {prop}")
    require(0 < len(doc.attributes("meta", name="description")[0]["content"]) <= 150, f"{path} description")
    require(all(doc.attributes(t) for t in ("header", "main", "section", "footer")), f"{path} page structure")
    require(all("alt" in im and im.get("loading") == "lazy" for im in doc.attributes("img")), f"{path} images")
    scripts = [x["src"] for x in doc.attributes("script") if "src" in x]
    expected_scripts = ["lucide", "portal"]
    if path in ("/privacy", "/terms"):
        expected_scripts.insert(1, "policy")
        require(doc.attributes("time", datetime="2026-12-13"), f"{path} update date")
        require("superagi.ai@gmail.com" in html and "legal.operator" not in html, f"{path} contact")
        if lang == "en":
            require(not re.search(r"[\u3400-\u9fff]", html), f"{path} untranslated English HTML")
    require(len(scripts) == len(expected_scripts) and
            all(re.fullmatch(rf"/site-assets/{key}\.[0-9a-f]{{16}}\.js", src)
                for key, src in zip(expected_scripts, scripts)), f"{path} local scripts")
    require(doc.attributes("div", id="chat-drawer") and doc.attributes("button", id="footer-open-chat"), "support entry")
    require(not any("github.com" in x.get("href","") for x in doc.attributes("a", id="btn-footer-github")), "retired repository link")
    styles = [x["href"] for x in doc.attributes("link", rel="stylesheet")]
    require(len(styles) == 2 and all(x.startswith("/site-assets/") for x in styles), "local CSS")
    require(not re.search(r"cdn\.tailwindcss\.com|unpkg\.com|fonts\.(?:googleapis|gstatic)\.com", html), "external runtime dependency")
    linked = re.search(r'<script type="application/ld\+json">(.*?)</script>', html, re.S)
    require(linked and json.loads(linked.group(1))["@type"] == "Person", f"{path} JSON-LD")
    if path == "/":
        for control in ("btn-header-login", "btn-header-signup", "btn-header-console"):
            buttons = doc.attributes("button", id=control)
            require(len(buttons) == 1 and "hidden" in buttons[0], f"initial visibility of {control}")
        hero = re.search(r'<button\b[^>]*\bid="btn-hero-trial"[^>]*>(.*?)</button>', html, re.S)
        require(hero and 'data-i18n="nav.console"' in hero[1], "initial console entry")
    if path in ("/", "/terms"):
        trial = "trial credit" if lang == "en" and path == "/terms" else "体验金"
        require(trial in html.lower() and "¥5.00" not in html, f"{path} trial copy")


def inspect_asset(body, path):
    if path == "/sitemap.xml":
        root = ET.fromstring(body)
        ns = {"s": "http://www.sitemaps.org/schemas/sitemap/0.9", "x": "http://www.w3.org/1999/xhtml"}
        expected = {"https://" + APEX + p for p in PAGES}
        require({e.text for e in root.findall("s:url/s:loc", ns)} == expected, "sitemap destinations")
        for entry in root.findall("s:url", ns):
            base = entry.findtext("s:loc", namespaces=ns).split("?")[0]
            links = {l.get("hreflang"): l.get("href") for l in entry.findall("x:link", ns)}
            if base == "https://" + APEX + "/":
                require(links == {"en": base + "?lang=en", "zh-CN": base + "?lang=zh"}, "sitemap alternates")
    elif path == "/robots.txt":
        require(b"Sitemap: https://onebridge.site/sitemap.xml" in body and b"Allow: /" in body, "robots")
    elif path == "/og-cover.png":
        require(body.startswith(b"\x89PNG\r\n\x1a\n") and struct.unpack(">II", body[16:24]) == (1200, 630), "cover dimensions")
    else:
        require(ET.fromstring(body).tag.endswith("}svg"), "brand SVG")


def fetch(host, path, *, tls=True):
    connection = (http.client.HTTPSConnection(host, timeout=15, context=ssl.create_default_context())
                  if tls else http.client.HTTPConnection(host, timeout=15))
    try:
        connection.request("GET", path)
        result = connection.getresponse()
        return result.status, result.headers, result.read()
    finally:
        connection.close()


def verify_source(directory):
    source_dir = Path(__file__).resolve().parent
    if not (source_dir / "landing-source.html").is_file():
        return
    source = (source_dir / "landing-source.html").read_text().replace("<!-- public-footer -->", (source_dir / "public-footer.html").read_text().strip())
    source = source.replace("<!-- member-menu -->",(source_dir / "member-menu.html").read_text().strip())
    require(not (directory / "site-assets/window/window.js").exists(), "retired desktop preview is public")
    require(not IMPLEMENTATION_COPY.search(source), "landing page contains internal implementation copy")
    for name in ("tools-light", "tools-dark", "commands", "widget", "diff", "snapshots", "doctor", "skills", "mcp", "prompts"):
        photo = directory / "site-assets/screens" / (name + ".webp")
        data = photo.read_bytes()
        require(data[:4] == b"RIFF" and data[8:12] == b"WEBP", "invalid desktop capture: " + name)
        require(data == (source_dir / "screens" / photo.name).read_bytes(), "incorrect capture: " + name)
        require(f'src="/site-assets/screens/{photo.name}"' in source, "missing gallery image: " + name)
    built = (directory / "index.html").read_text()
    public_copy = {
        "99.98% 在线": "网关状态",
        "99.98% Online": "Gateway status",
        "生产边缘节点实时状态（示例数据）": "生产网关状态",
        "Live Edge Node Status (Sample Data)": "Production gateway status",
        "所有推理请求走独立隔离网关通道，实时透明结算。": "网关健康页提供当前服务状态。",
        "All inference traffic runs on isolated gateway pools with real-time settlement.":
            "The gateway health endpoint reports its current status.",
    }
    for label, pattern in (
        ("body", r"<body\b.*?(?=<script>)"), ("styles", r"<style>.*?</style>"),
        ("dictionary", r"const I18N = \{.*?\n    \};"),
        ("logo", r"function buildLogoSvg\(size\).*?\n    \}"),
    ):
        original = re.search(pattern, source, re.S)
        require(original, f"missing {label} in approved source")
        expected = original[0]
        if label in ("body", "dictionary"):
            for before, after in public_copy.items():
                expected = expected.replace(before, after)
        require(expected in built, f"approved {label} differs beyond documented public copy")
    sitemap = (source_dir / "sitemap-source.xml").read_text()
    require((directory / "sitemap.xml").read_text() == sitemap.replace("https://api.onebridge.site/", "https://onebridge.site/"), "sitemap source changed")
    fonts = directory / "site-assets" / "fonts"
    for name, extension in (("landing", "css"), ("lucide", "js"), ("portal", "js")):
        pattern = rf'/site-assets/({name}\.([0-9a-f]{{16}})\.{extension})'
        match = re.search(pattern, built)
        require(match, f"missing {name} reference")
        payload = (directory / "site-assets" / match[1]).read_bytes()
        require(hashlib.sha256(payload).hexdigest().startswith(match[2]), f"{name} digest")
    for name in ("privacy", "terms"):
        for suffix in (".html", ".en.html"):
            document = (directory / (name + suffix)).read_text()
            match = re.search(r'/site-assets/(policy\.([0-9a-f]{16})\.js)', document)
            require(match, f"missing {name} script")
            payload = (directory / "site-assets" / match[1]).read_bytes()
            require(hashlib.sha256(payload).hexdigest().startswith(match[2]), f"{name} script digest")
    references = set(re.findall(r"url\(([^)]+)\)", (fonts / "fonts.css").read_text()))
    require(references, "empty font stylesheet")
    for name in references:
        require(re.fullmatch(r"[0-9a-f]{24}\.woff2", name), "unexpected font asset")
        body = (fonts / name).read_bytes()
        require(body.startswith(b"wOF2") and hashlib.sha256(body).hexdigest().startswith(name[:24]), "font digest")


def verify(directory, live):
    if directory:
        verify_source(directory)
    hashes = {}
    for host in ((APEX, API) if live else (APEX,)):
        for path, name in PAGES.items():
            for lang, suffix, query in (("zh-CN", "", ""), ("en", ".en", "?lang=en")):
                if live:
                    status, headers, body = fetch(host, path + query)
                    require(status == 200 and headers.get("Location") is None, f"{host}{path} HTTP {status}")
                    require(headers.get("Content-Type") == "text/html; charset=utf-8", f"{host}{path} MIME")
                    require(headers.get("X-Content-Type-Options") == "nosniff" and headers.get("Referrer-Policy") == "strict-origin-when-cross-origin", f"{host}{path} security headers")
                else:
                    body = (directory / (name + suffix + ".html")).read_bytes()
                inspect_html(body, path, lang)
                digest = hashlib.sha256(body).digest()
                require(hashes.setdefault((path, lang), digest) == digest, f"origins differ for {path} {lang}")
                if live and directory:
                    require(body == (directory / (name + suffix + ".html")).read_bytes(), f"release mismatch for {host}{path}")
        for path, mime in MIMES.items():
            if live:
                status, headers, body = fetch(host, path)
                require(status == 200 and headers.get("Content-Type") == mime, f"{host}{path} HTTP {status} or MIME")
            else:
                body = (directory / path[1:]).read_bytes()
            inspect_asset(body, path)
            if live and directory:
                require(body == (directory / path[1:]).read_bytes(), f"release mismatch for {host}{path}")
    if live:
        for tls in (True, False):
            for path in ("/", "/privacy?lang=en"):
                status, headers, _ = fetch("www." + APEX, path, tls=tls)
                require(status == 301 and headers.get("Location") == "https://" + APEX + path, "www redirect")
        for path in ("/v1/messages", "/v1/responses", "/api/v1/settings/public"):
            require(fetch(APEX, path)[0] == 404, f"website isolation {path}")
        require(fetch(API, "/health")[0] == 200, "gateway health")
    print("PASS | 6 localized pages, sitemap, robots, logo, cover, metadata, trial copy, brand scan" +
          (", HTTPS, origin parity, www redirects, gateway isolation and health" if live else ""))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dir", type=Path)
    parser.add_argument("--live", action="store_true")
    args = parser.parse_args()
    if not args.dir and not args.live:
        parser.error("supply --dir BUILD_DIRECTORY or --live")
    try:
        verify(args.dir, args.live)
    except (ValueError, OSError) as error:
        sys.exit(str(error))
