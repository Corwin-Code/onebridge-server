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
PAGES = {"/": "index", "/privacy": "privacy", "/terms": "terms"}
MIMES = {
    "/sitemap.xml": "application/xml; charset=utf-8",
    "/robots.txt": "text/plain; charset=utf-8",
    "/brand.svg": "image/svg+xml",
    "/og-cover.png": "image/png",
}
BLOCKED = re.compile(r"sub2api|cc-switch|supergpt|kiro credit|3\.00", re.I)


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
    require(not BLOCKED.search(html), f"{path} contains an excluded term")
    doc = Metadata()
    doc.feed(html)
    url = "https://" + APEX + path + ("?lang=en" if lang == "en" else "")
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
    require(not any(x.get("src") for x in doc.attributes("script")), f"{path} unexpected remote runtime")
    linked = re.search(r'<script type="application/ld\+json">(.*?)</script>', html)
    require(linked and json.loads(linked.group(1))["@type"] == "Person", f"{path} JSON-LD")
    if path in ("/", "/terms"):
        require("¥5.00" in html, f"{path} trial amount")


def inspect_asset(body, path):
    if path == "/sitemap.xml":
        root = ET.fromstring(body)
        ns = {"s": "http://www.sitemaps.org/schemas/sitemap/0.9", "x": "http://www.w3.org/1999/xhtml"}
        expected = {"https://" + APEX + p + q for p in PAGES for q in ("", "?lang=en")}
        require({e.text for e in root.findall("s:url/s:loc", ns)} == expected, "sitemap destinations")
        for entry in root.findall("s:url", ns):
            base = entry.findtext("s:loc", namespaces=ns).split("?")[0]
            links = {l.get("hreflang"): l.get("href") for l in entry.findall("x:link", ns)}
            require(links == {"en": base + "?lang=en", "zh-CN": base, "x-default": base}, "sitemap alternates")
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


def verify(directory, live):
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
    print("PASS | 6 localized pages, 4 assets, metadata, trial amount, brand scan" +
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
