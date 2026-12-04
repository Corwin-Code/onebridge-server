import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { cp, mkdir, readFile, writeFile, copyFile } from "node:fs/promises";
import { createRequire } from "node:module";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const require = createRequire(import.meta.url);
const dest = resolve(process.argv[2] || join(here, "dist"));
const assets = join(dest, "site-assets");
const apex = "https://onebridge.site";
const api = "https://api.onebridge.site";
const source = await readFile(join(here, "landing-source.html"), "utf8");
const legal = JSON.parse(await readFile(join(here, "legal-copy.json"), "utf8"));
const escape = (value) => value.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;");

function replaceOnce(input, original, value) {
  const index = input.indexOf(original);
  if (index < 0 || input.indexOf(original, index + original.length) >= 0) {
    throw new Error("Expected one prototype fragment: " + original.slice(0, 85));
  }
  return input.slice(0, index) + value + input.slice(index + original.length);
}

async function asset(name, extension, bytes) {
  const digest = createHash("sha256").update(bytes).digest("hex").slice(0, 16);
  const filename = name + "." + digest + "." + extension;
  await writeFile(join(assets, filename), bytes);
  return "/site-assets/" + filename;
}

await mkdir(assets, { recursive: true });
const compiled = execFileSync(process.execPath, [
  require.resolve("tailwindcss/lib/cli.js"), "-c", join(here, "tailwind.config.cjs"),
  "-i", join(here, "tailwind-input.css"),
], { cwd: here, env: { ...process.env, BROWSERSLIST_IGNORE_OLD_DATA: "true" } });
// The CLI's default cssnano colormin rounds translucent palette colors to HSL.
// Level zero removes formatting while preserving the computed RGBA channels.
const CleanCSS = require("clean-css");
const css = new CleanCSS({ level: 0, rebase: false }).minify(compiled.toString());
if (css.errors.length) throw new Error(css.errors.join("\n"));
const stylesheet = await asset("landing", "css", css.styles);
const lucide = await readFile(join(dirname(require.resolve("lucide/package.json")), "dist/umd/lucide.min.js"));
const icons = await asset("lucide", "js", lucide);
await copyFile(join(dirname(require.resolve("lucide/package.json")), "dist/umd/lucide.min.js.map"), join(assets, "lucide.min.js.map"));
await copyFile(require.resolve("lucide/LICENSE"), join(assets, "lucide-LICENSE.txt"));
await cp(join(here, "fonts"), join(assets, "fonts"), { recursive: true });

function wireEntries(html) {
  let page = replaceOnce(html, "          closeModal();\n          showToast(md.loginSent);",
    "          window.location.assign(type === 'signup' ? '" + api + "/register' : '" + api + "/login');");
  for (const [provider, label] of [["github", "GitHub"], ["google", "Google"]]) {
    page = replaceOnce(page, "closeModal(); showToast('" + label + " OAuth PKCE (Demo)');",
      "window.location.assign('" + api + "/api/v1/auth/oauth/" + provider + "/start');");
  }
  page = replaceOnce(page, "closeModal(); showToast(md.consoleToast);",
    "window.location.assign('" + api + "/dashboard');");
  // Keep the summary modal and its copy. Its existing title also links to the full policy.
  page = replaceOnce(page, '<div class="font-heading text-lg font-bold text-charcoal-950">${title}</div>',
    '<div class="font-heading text-lg font-bold text-charcoal-950" role="link" tabindex="0" data-policy-link="/${type}">${title}</div>');
  page = replaceOnce(page, "      box.innerHTML = html;", `      box.innerHTML = html;
      const policy = box.querySelector('[data-policy-link]');
      if (policy) {
        const visit = () => window.location.assign(policy.dataset.policyLink);
        policy.addEventListener('click', visit);
        policy.addEventListener('keydown', (e) => { if (e.key === 'Enter') visit(); });
      }`);
  return page;
}

function publicHead(html) {
  const start = html.indexOf('  <link rel="dns-prefetch"');
  const end = html.indexOf('  <script type="application/ld+json">', start);
  if (start < 0 || end < 0) throw new Error("Missing prototype dependency links");
  let page = html.slice(0, start) +
    '  <link rel="stylesheet" href="/site-assets/fonts/fonts.css" />\n' +
    '  <link rel="icon" type="image/svg+xml" href="/brand.svg" />\n' +
    '  <link rel="privacy-policy" href="/privacy" /><link rel="terms-of-service" href="/terms" />\n' +
    html.slice(end);
  const scripts = page.match(/  <script src="https:\/\/cdn\.tailwindcss\.com\/3\.4\.17"><\/script>[\s\S]*?tailwind\.config\s*=[\s\S]*?  <\/script>/);
  if (!scripts) throw new Error("Missing prototype runtime scripts");
  page = replaceOnce(page, scripts[0], '  <script src="' + icons + '"></script>');
  // The browser compiler appends its CSS after the author's style element.
  page = replaceOnce(page, "</head>", '  <link rel="stylesheet" href="' + stylesheet + '" />\n</head>');
  const boundary = page.indexOf("</head>");
  return page.slice(0, boundary).replaceAll(api + "/", apex + "/") + page.slice(boundary);
}

let layout = wireEntries(publicHead(source));
const storedLanguage = "if (savedLang === 'zh' || savedLang === 'en') state.lang = savedLang;";
layout = replaceOnce(layout, storedLanguage, storedLanguage +
  "\n      const requestedLang = new URLSearchParams(location.search).get('lang');" +
  "\n      if (requestedLang === 'zh' || requestedLang === 'en') state.lang = requestedLang;");
// Preserve interactive switching even when a locale was previously specified in the URL.
layout = replaceOnce(layout, "      try { localStorage.setItem('ob_landing_lang', state.lang); } catch (_) {}",
  "      try { localStorage.setItem('ob_landing_lang', state.lang); } catch (_) {}" +
  "\n      const url = new URL(location.href); if (url.searchParams.has('lang')) { url.searchParams.set('lang', state.lang); history.replaceState(null, '', url); }");

function legalMain(kind, lang) {
  const words = (key) => '<span data-i18n="legal.' + key + '">' + escape(legal[key][lang]) + '</span>';
  const groups = kind === "privacy"
    ? [["pv1", "pv1b"], ["pv2", "pv2b", "pv2c"], ["pv3", "pv3b"], ["pv4", "pv4b"], ["pv5", "pv5b"]]
    : [["tm1", "tm1b"], ["tm2", "creditTerms"], ["tm3", "tm3b"], ["tm4", "tm4b"], ["tm5", "tm5b"]];
  const links = '<p><a class="text-tealcta-700 underline" href="https://developers.google.com/terms/api-services-user-data-policy">' + words("googlePolicy") + '</a> · <a class="text-tealcta-700 underline" href="https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement">' + words("githubPolicy") + "</a></p>";
  const sections = groups.map(([title, ...body]) =>
    '<article class="space-y-4"><h2 class="font-heading text-2xl font-bold text-charcoal-950">' +
    words(title) + '</h2>' + body.map(k => '<p class="prose-measure">' + words(k) + '</p>').join('') +
    (title === "pv2" ? links : '') + '</article>').join('');
  return '<main id="top" class="flex-1"><section class="py-24 sm:py-28 px-5 sm:px-8">' +
    '<div class="max-w-3xl mx-auto space-y-6 prose-stack"><header class="space-y-4">' +
    '<h1 class="font-heading text-[36px] sm:text-[48px] font-extrabold tracking-[-0.025em] text-charcoal-950 leading-[1.24]">' + words(kind) + '</h1>' +
    '<p class="prose-measure">' + words(kind + "Intro") + '</p><p class="text-sm text-charcoal-500">' +
    words("operator") + ' · ' + words("updated") + '</p></header>' + sections +
    '<article class="space-y-4"><h2 class="font-heading text-2xl font-bold">' + words("support") +
    '</h2><a class="text-tealcta-700 underline" href="mailto:superagi.ai@gmail.com">superagi.ai@gmail.com</a></article></div></section></main>';
}

function legalPage(kind, lang) {
  const main = layout.match(/<main\b[\s\S]*?<\/main>/)[0];
  let page = replaceOnce(layout, main, legalMain(kind, lang));
  page = page.replace(/href="#(top|why|desktop|pricing|quickstart|faq)"/g, 'href="/#$1"');
  page = page.replace(/<title>[^<]*<\/title>/, '<title>' + escape(legal[kind + "Title"][lang]) + '</title>');
  for (const [attribute, key] of [["name=\"description\"", "Desc"], ["property=\"og:description\"", "Desc"], ["property=\"og:title\"", "Title"]]) {
    page = page.replace(new RegExp('(<meta ' + attribute + ' content=")[^"]*(")'), (_, a, b) => a + escape(legal[kind + key][lang]) + b);
  }
  page = page.replace(/(<(?:link rel="canonical" href|meta property="og:url" content)=")https:\/\/onebridge\.site\/(")/g, '$1' + apex + '/' + kind + '$2');
  const translations = ["zh", "en"].map((code, i) => {
    const own = Object.fromEntries(Object.entries(legal).map(([key, text]) => ['legal.' + key, text[i]]));
    own.pageTitle = legal[kind + "Title"][i];
    return 'Object.assign(I18N.' + code + ', ' + JSON.stringify(own).replaceAll('<', '\\u003c') + ');';
  }).join('\n');
  page = replaceOnce(page, '    const state = {', translations + '\n    const state = {');
  // Legal routes share the original navigation, modals, translations and effects.
  // The desktop preview, estimator and FAQ belong to the landing route.
  for (const [name, id] of [["renderDesktopMockup", "desktop-mockup"], ["updateCalculator", "calc-m-slider"], ["renderFaq", "faq-list"]]) {
    const start = 'function ' + name + '() {';
    page = replaceOnce(page, start, start + "\n      if (!document.getElementById('" + id + "')) return;");
  }
  page = page.replace(/(document\.getElementById\('[^']+'\))\.addEventListener/g, '$1?.addEventListener');
  return page;
}

for (const lang of [0, 1]) {
  const suffix = lang ? ".en.html" : ".html";
  for (const page of ["index", "privacy", "terms"]) {
    let html = page === "index" ? layout : legalPage(page, lang);
    const canonical = apex + "/" + (page === "index" ? "" : page);
    const alternates = [["zh-CN", "?lang=zh"], ["en", "?lang=en"], ["x-default", ""]]
      .map(([locale, query]) => '<link rel="alternate" hreflang="' + locale + '" href="' + canonical + query + '" />').join("\n");
    html = replaceOnce(html, "</head>", alternates + "\n</head>");
    if (lang) html = replaceOnce(html, '<html lang="zh-CN"', '<html lang="en"');
    await writeFile(join(dest, page + suffix), html);
  }
}
const logo = source.match(/function buildLogoSvg\(size\) \{\s*return `\s*(<svg[\s\S]*?<\/svg>)/);
if (!logo) throw new Error("Missing original SVG logo");
await writeFile(join(dest, "brand.svg"), logo[1].replaceAll("${size}", "36"));
await copyFile(join(here, "og-cover.png"), join(dest, "og-cover.png"));
await writeFile(join(dest, "sitemap.xml"), (await readFile(join(here, "sitemap-source.xml"), "utf8")).replaceAll(api + "/", apex + "/"));
await writeFile(join(dest, "robots.txt"), "User-agent: *\nAllow: /\nSitemap: " + apex + "/sitemap.xml\n");
