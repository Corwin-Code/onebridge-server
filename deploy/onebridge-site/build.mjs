import { mkdir, readFile, writeFile, copyFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { dirname, resolve, join } from "node:path";
import { createRequire } from "node:module";
import { copy } from "./content.mjs";

const here = dirname(fileURLToPath(import.meta.url)),
  out = resolve(process.argv[2] || join(here, "dist"));
const frontend = createRequire(join(here, "../../frontend/package.json"));
const { transform } = createRequire(frontend.resolve("vite/package.json"))(
  "esbuild",
);
const origin = "https://onebridge.site",
  api = "https://api.onebridge.site";
const releases = "https://github.com/Corwin-Code/onebridge-desktop/releases",
  mail = "mailto:superagi.ai@gmail.com";
const css = (
  await transform(await readFile(join(here, "site.css"), "utf8"), {
    loader: "css",
    minify: true,
    legalComments: "none",
    target: "safari15",
  })
).code.trim();
const js = (
  await transform(await readFile(join(here, "site.js"), "utf8"), {
    minify: true,
    legalComments: "none",
    target: "es2020",
  })
).code.trim();
const pages = [
  ["/", "home", "index"],
  ["/privacy", "privacy", "privacy"],
  ["/terms", "terms", "terms"],
];
const canonical = (path, en) => origin + path + (en ? "?lang=en" : "");
const esc = (s) =>
  String(s)
    .replaceAll("&", "&amp;")
    .replaceAll('"', "&quot;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;");
const paths = {
  download: "M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4",
  code: "m8 6-6 6 6 6m8-12 6 6-6 6m-3-16-2 20",
  shield: "m12 3 8 3v6c0 4-3 7-8 10-5-3-8-6-8-10V6z M8 12l3 3 5-6",
  ledger: "M5 3h13v18l-3-2-3 2-3-2-4 2z M8 8h7m-7 4h5",
  cache: "m4 7 8-4 8 4-8 4z m0 5 8 4 8-4m-16 5 8 4 8-4",
  tools: "M3 4h18v12H3z M8 21h8m-4-5v5",
  mail: "M3 5h18v14H3z m0 1 9 7 9-7",
  close: "m6 6 12 12m0-12L6 18",
  plug: "m7 4 8 8m-3-10 8 8m-3-1-5 5a5 5 0 0 1-7-7l5-5m-5 13-4 5",
  arrow: "M4 12h15m-6-6 6 6-6 6",
  sliders: "M4 7h6m4 0h6M4 17h11m4 0h1m-10-13v6m5 4v6",
};
const icon = (k) =>
  `<svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><path d="${paths[k]}"/></svg>`;
const logo = (size) =>
  `<img width="${size}" height="${size}" src="/brand.svg" alt="" loading="lazy">`;

function render(path, page, en) {
  const keys = new Set();
  function word(k) {
    if (!copy[k]) throw Error("Unknown translation " + k);
    keys.add(k);
    return esc(copy[k][en ? 1 : 0]);
  }
  const t = (k) => `<span data-t="${k}">${word(k)}</span>`;
  const a11y = (k) => `aria-label="${word(k)}" data-label="${k}"`;
  const anchor = (key, href, cls = "", attrs = "") =>
    `<a class="${cls}" href="${href}" ${attrs}>${t(key)}</a>`;
  const local = (key, p, cls = "") =>
    anchor(key, p + (en ? "?lang=en" : ""), cls, `data-local="${p}"`);
  const title = page + "Title",
    desc = page + "Desc";
  word(title);
  word(desc);
  const brand = `<a class="brand" href="/${en ? "?lang=en" : ""}" data-local="/">${logo(35)}OneBridge</a>`;
  const header = `<a class="skip" href="#main">${t("skip")}</a><div class="loading-line" aria-hidden="true"></div><header class="site-head"><div class="navrow">${brand}<nav class="navlinks" ${a11y("nav")}>${
    page === "home"
      ? [
          ["features", "why"],
          ["desktop", "desktop"],
          ["pricing", "pricing"],
          ["start", "quickstart"],
          ["faq", "faq"],
        ]
          .map(([k, id]) => anchor(k, "#" + id))
          .join("")
      : local("home", "/")
  }</nav><div class="actions"><div class="langs" role="group" ${a11y("language")}><a href="${path}?lang=zh" lang="zh-CN" hreflang="zh-CN" data-lang="zh" aria-current="${!en}">中文</a><a href="${path}?lang=en" lang="en" hreflang="en" data-lang="en" aria-current="${en}">EN</a></div>${anchor("login", api + "/login", "nav-login")}${anchor("download", releases, "btn primary small", 'data-modal="download"')}</div></div></header>`;
  const footer = `<footer><div class="wrap footer-row">${brand}<nav ${a11y("footerNav")}>${local("privacy", "/privacy")}${local("terms", "/terms")}<a class="social" href="${mail}" data-modal="support">${icon("mail")}${t("support")}</a>${anchor("console", api + "/dashboard")}</nav></div></footer>`;
  function dialog(id, k, body) {
    return `<dialog id="dialog-${id}" aria-labelledby="title-${id}"><button class="x" ${a11y("close")} data-close>${icon("close")}</button><h2 id="title-${id}">${t(k)}</h2>${body}</dialog>`;
  }
  const dialogs =
    dialog(
      "download",
      "dialogDownload",
      `<p>${t("dlBody")}</p><div class="actions">${anchor("releases", releases, "btn primary")}</div>`,
    ) +
    dialog(
      "support",
      "support",
      `<p>${t("supportBody")}</p><a class="social text-link" href="${mail}">${icon("mail")}superagi.ai@gmail.com</a>`,
    ) +
    (page === "home"
      ? dialog(
          "register",
          "authTitle",
          `<p>${t("creditTerms")}</p><div class="actions">${anchor("register", api + "/register", "btn primary")}${anchor("haveAccount", api + "/login", "text-link")}</div><p>${t("authLegal")}</p><div class="actions">${local("privacy", "/privacy", "text-link")}${local("terms", "/terms", "text-link")}</div>`,
        )
      : "");
  function preview() {
    for (const k of [
      "connected",
      "resetPreview",
      "ready",
      "connect",
      "selected",
      "choose",
    ])
      word(k);
    const option = (m, c) =>
      `<button data-mode="${m}" aria-pressed="${m === "simple"}">${icon(c)}${t(m)}</button>`;
    const card = (name, file) =>
      `<div class="tool"><div class="tool-head"><b>${name}</b><span class="status" data-connected>${word("ready")}</span></div><div class="tool-foot code">${file}</div></div>`;
    const profile = (name, detail) =>
      `<div class="tool"><div class="tool-head"><b>${t(name)}</b><button class="small status" data-profile="${name}" aria-pressed="${name === "hosted"}">${word(name === "hosted" ? "selected" : "choose")}</button></div><div class="tool-foot">${detail}</div></div>`;
    const side = (m, items) =>
      `<div data-panel="${m}"${m === "pro" ? " hidden" : ""}>${items.map(([k, i]) => `<div class="sideitem">${icon(i)}${t(k)}</div>`).join("")}</div>`;
    return `<section id="desktop" class="wrap stage" ${a11y("mockLabel")}><div class="stage-bar"><div class="stage-label"><h2>${t("previewTitle")}</h2>${t("previewHint")}</div><div class="switch" role="group" ${a11y("modes")}>${option("simple", "tools")}${option("pro", "sliders")}</div></div><div class="frame"><div class="frame-bar"><div class="row"><span class="lights" aria-hidden="true"><i></i><i></i><i></i></span>${logo(22)}<b>OneBridge Desktop</b></div><span class="credit">${t("previewCredit")} · ¥5.00</span></div><div class="frame-body"><aside class="sidebar">${side(
      "simple",
      [
        ["tools", "tools"],
        ["usage", "ledger"],
        ["devices", "shield"],
      ],
    )}${side("pro", [
      ["configs", "sliders"],
      ["addOns", "plug"],
      ["usage", "ledger"],
    ])}</aside><div class="workspace"><div data-panel="simple"><div class="banner"><div><h3>${t("simpleTitle")}</h3><p>${t("simpleBody")}</p></div><button id="connect" class="btn primary small">${word("connect")}</button></div><div class="toolgrid">${card("Claude Code", "~/.claude/settings.json")}${card(t("codexLabel"), "~/.codex/config.toml")}</div></div><div data-panel="pro" hidden><div class="banner"><div><h3>${t("proTitle")}</h3><p>${t("proBody")}</p></div></div><div class="toolgrid">${profile("hosted", "api.onebridge.site")}${profile("custom", t("customDetail"))}</div></div></div></div></div></section>`;
  }
  function landing() {
    const feature = (id, symbol, extras = "", dark = false) =>
      `<article class="card${dark ? " ink" : ""}"><span class="symbol">${icon(symbol)}</span><h3>${t(id + "Title")}</h3><p>${t(id + "Body")}</p>${extras}</article>`;
    const outputs = (id, val) => `<output data-out="${id}">${val}</output>`;
    const slider = (id, max, min, initial) =>
      `<div><label for="${id}" class="price-line">${t(id)}${outputs(id, initial + (id === "ratio" ? "%" : ""))}</label><input type="range" id="${id}" min="${min}" max="${max}" value="${initial}"></div>`;
    const faqRows = [
      ["f1", "a1"],
      ["f2", "a2"],
      ["f3", "creditTerms"],
      ["f4", "a4"],
    ];
    return `<main id="main"><section class="hero wrap"><span class="pill tag">${t("platforms")}</span><h1>${t("hero1")}<br><span class="accent">${t("hero2")}</span></h1><p class="lead">${t("lead")}</p><div class="hero-actions"><a class="btn primary" href="${releases}" data-modal="download">${icon("download")}${t("downloadAction")}</a>${anchor("trialAction", api + "/register", "btn", 'data-modal="register"')}</div><div class="tags">${[
      ["native", "code"],
      ["restore", "shield"],
      ["billing", "ledger"],
    ]
      .map(([k, i]) => `<span class="tag">${icon(i)}${t(k)}</span>`)
      .join("")}</div></section>${preview()}
    <section class="section" id="why" data-reveal><div class="wrap"><div class="section-head"><p class="eyebrow">${t("features")}</p><h2>${t("featureTitle")}</h2></div><div class="features">${feature("protocol", "plug", '<div class="chips"><span>/v1/messages</span><span>/v1/responses</span></div>')}${feature("ledger", "ledger", "", true)}${feature("cache", "cache")}${feature("config", "shield")}</div></div></section>
    <section class="section" id="pricing" data-reveal><div class="wrap"><div class="section-head"><p class="eyebrow">${t("pricing")}</p><h2>${t("calcTitle")}</h2><p>${t("calcIntro")}</p></div><div class="calc"><div class="fields"><div class="model-tabs" role="group" ${a11y("model")}>${["Claude Sonnet 4.6", "Claude Opus 4.6", "GPT-5.3 Codex"].map((s, i) => `<button data-model="${i}" aria-pressed="${!i}">${s}</button>`).join("")}</div>${slider("volume", 100, 1, 10)}${slider("ratio", 100, 0, 60)}<div class="rates"><span>${t("unitRate")} ${outputs("unitRate", "¥21.60")}</span><span>${t("readRate")} ${outputs("readRate", "¥2.16")}</span></div></div><div class="results" aria-live="polite">${[
      ["base", "¥216.00"],
      ["cached", "¥99.36"],
      ["saved", "¥116.64"],
    ]
      .map(
        ([k, v]) =>
          `<div class="price-line ${k === "saved" ? "total" : ""}">${t(k)}<b class="amount" data-out="${k}">${v}</b></div>`,
      )
      .join(
        "",
      )}</div></div><p class="estimate-note">${t("calcNote")}</p><div class="pricegrid"><article class="plan featured"><h3>${t("trial")}</h3><div class="big">¥5.00</div><p>${t("creditTerms")}</p>${anchor("register", api + "/register", "btn small", 'data-modal="register"')}</article><article class="plan"><h3>${t("payg")}</h3><p>${t("paygBody")}</p>${anchor("viewPrices", api + "/onebridge", "btn small")}</article><article class="plan"><h3>${t("byok")}</h3><p>${t("byokBody")}</p>${anchor("seePro", "#desktop", "btn small", "data-preview-pro")}</article></div></div></section>
    <section class="section" id="quickstart" data-reveal><div class="wrap"><div class="section-head"><p class="eyebrow">${t("start")}</p><h2>${t("stepsTitle")}</h2></div><ol class="steps">${[1, 2, 3].map((i) => `<li class="step"><h3>${t("s" + i)}</h3><p>${t("s" + i + "b")}</p></li>`).join("")}</ol></div></section><section class="section faq" id="faq" data-reveal><div class="narrow"><h2>${t("faq")}</h2>${faqRows.map(([q, a]) => `<details><summary>${t(q)}</summary><p>${t(a)}</p></details>`).join("")}<div class="last"><h2>${t("lastTitle")}</h2>${anchor("console", api + "/dashboard", "btn primary")}</div></div></section></main>`;
  }
  function legal() {
    const privacy = page === "privacy";
    const groups = privacy
      ? [
          ["pv1", "pv1b"],
          ["pv2", "pv2b", "pv2c"],
          ["pv3", "pv3b"],
          ["pv4", "pv4b"],
          ["pv5", "pv5b"],
        ]
      : [
          ["tm1", "tm1b"],
          ["tm2", "creditTerms"],
          ["tm3", "tm3b"],
          ["tm4", "tm4b"],
          ["tm5", "tm5b"],
        ];
    return `<main id="main" class="legal narrow"><header><h1>${t(privacy ? "privacy" : "terms")}</h1><p class="intro">${t(privacy ? "privacyIntro" : "termsIntro")}</p><p class="meta">${t("operator")} · ${t("updated")}</p></header>${groups.map(([key, ...body]) => `<article><h2>${t(key)}</h2>${body.map((k) => `<p>${t(k)}</p>`).join("")}${key === "pv2" ? `<div class="links">${anchor("googlePolicy", "https://developers.google.com/terms/api-services-user-data-policy")}${anchor("githubPolicy", "https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement")}</div>` : ""}</article>`).join("")}<section><h2>${t("support")}</h2><a class="social" href="${mail}">${icon("mail")}superagi.ai@gmail.com</a></section><nav ${a11y("related")}>${privacy ? local("terms", "/terms") : local("privacy", "/privacy")}</nav></main>`;
  }
  const body = page === "home" ? landing() : legal();
  const data = {
    path,
    origin,
    title,
    description: desc,
    words: Object.fromEntries([...keys].map((k) => [k, copy[k]])),
  };
  const json = (o) => JSON.stringify(o).replaceAll("<", "\\u003c");
  const person = {
    "@context": "https://schema.org",
    "@type": "Person",
    "@id": origin + "/#maintainer",
    name: "Corwin-Code",
    url: "https://github.com/Corwin-Code",
    worksFor: { "@type": "Organization", name: "OneBridge", url: origin + "/" },
  };
  return `<!doctype html><html lang="${en ? "en" : "zh-CN"}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light"><meta name="theme-color" content="#FAF9F5"><title>${word(title)}</title><meta name="description" content="${word(desc)}"><link rel="canonical" href="${canonical(path, en)}"><link rel="alternate" hreflang="zh-CN" href="${canonical(path, false)}"><link rel="alternate" hreflang="en" href="${canonical(path, true)}"><link rel="alternate" hreflang="x-default" href="${canonical(path, false)}"><link rel="icon" type="image/svg+xml" href="/brand.svg"><meta property="og:type" content="website"><meta property="og:site_name" content="OneBridge"><meta property="og:title" content="${word(title)}"><meta property="og:description" content="${word(desc)}"><meta property="og:url" content="${canonical(path, en)}"><meta property="og:locale" content="${en ? "en_US" : "zh_CN"}"><meta property="og:locale:alternate" content="${en ? "zh_CN" : "en_US"}"><meta property="og:image" content="${origin}/og-cover.png"><meta property="og:image:width" content="1200"><meta property="og:image:height" content="630"><meta property="og:image:alt" content="OneBridge · Claude Code &amp; Codex"><meta name="twitter:card" content="summary_large_image"><script type="application/ld+json">${json(person)}</script><style>${css}</style></head><body>${header}${body}${footer}${dialogs}<script id="page-data" type="application/json">${json(data)}</script><script>${js}</script></body></html>`.replace(
    />\s+</g,
    "><",
  );
}
await mkdir(out, { recursive: true });
for (const [path, page, file] of pages)
  for (const en of [false, true])
    await writeFile(
      join(out, file + (en ? ".en" : "") + ".html"),
      render(path, page, en),
    );
const links = pages.flatMap(([path]) =>
  [false, true].map(
    (en) =>
      `<url><loc>${canonical(path, en)}</loc><xhtml:link rel="alternate" hreflang="zh-CN" href="${canonical(path, false)}"/><xhtml:link rel="alternate" hreflang="en" href="${canonical(path, true)}"/><xhtml:link rel="alternate" hreflang="x-default" href="${canonical(path, false)}"/></url>`,
  ),
);
await writeFile(
  join(out, "sitemap.xml"),
  `<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:xhtml="http://www.w3.org/1999/xhtml">${links.join("")}</urlset>`,
);
await writeFile(
  join(out, "robots.txt"),
  `User-agent: *\nAllow: /\nSitemap: ${origin}/sitemap.xml\n`,
);
await copyFile(
  join(here, "../../frontend/public/logo.svg"),
  join(out, "brand.svg"),
);
await copyFile(join(here, "og-cover.png"), join(out, "og-cover.png"));
