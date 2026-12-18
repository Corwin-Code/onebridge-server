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
const fragment = name => readFile(join(here, name), "utf8");
const footer = (await fragment("public-footer.html")).trim();
const session = await fragment("public-session.js");
const avatar = (await fragment("member-menu.html")).trim();
const widget = (await fragment("support-widget.html")).trim();
const priceMain = (await fragment("pricing-main.html")).trim();
const estimator = await fragment("estimator.js");
const source = (await fragment("landing-source.html"))
  .replace("<!-- public-footer -->", footer).replace("<!-- member-menu -->",avatar)
  .replace("/* public session observer */", session)
  .replace("/* monthly estimator */", () => estimator);
const resourceSources = Object.fromEntries(await Promise.all(["guide","downloads"].map(async name =>
  [name, await fragment(name + "-source.html")])));
const controls = await fragment("resource-controls.js");
const publication = await fragment("installers.js");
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
// Only the icon set and brand mark are shared by the web console.
const common = join(assets,"window");
await mkdir(common,{recursive:true});
await copyFile(join(here,"brand.svg"),join(common,"brand.svg"));
await copyFile(require.resolve("lucide/LICENSE"),join(common,"lucide-LICENSE.txt"));
await cp(join(here,"screens"),join(assets,"screens"),{recursive:true,filter:file=>!file.endsWith(".DS_Store")});
const consoleDir=join(assets,"console");
await mkdir(consoleDir,{recursive:true});
const consoleHTML=await fragment("console/index.html");
await writeFile(join(consoleDir,"index.html"),consoleHTML.replace("</body>",'<script src="./portal-session.js"></script><script src="./portal.js" defer></script></body>'));
for(const file of ["console.js","management.js","commerce.js","operator-commerce.js","operator-models.js"])await copyFile(join(here,"console",file),join(consoleDir,file));
await copyFile(join(here,"public-session.js"),join(consoleDir,"portal-session.js"));
await copyFile(join(here,"portal.js"),join(consoleDir,"portal.js"));
const consoleCss=execFileSync(process.execPath,[require.resolve("tailwindcss/lib/cli.js"),"-c",join(here,"tailwind.config.cjs"),"-i",join(here,"tailwind-input.css")],{cwd:here,env:{...process.env,ONEBRIDGE_SURFACE:"console-source.html",BROWSERSLIST_IGNORE_OLD_DATA:"true"}});
await writeFile(join(consoleDir,"utilities.css"),new (require("clean-css"))({level:0,rebase:false}).minify(consoleCss.toString()).styles);
const chart=join(dirname(require.resolve("chart.js")),"chart.umd.js");
await writeFile(join(consoleDir,"chart.js"),(await readFile(chart,"utf8")).replace(/\/\/# sourceMappingURL=.*$/m,""));
await copyFile(join(dirname(chart),"../LICENSE.md"),join(consoleDir,"chart-LICENSE.txt"));
const compiled = execFileSync(process.execPath, [
  require.resolve("tailwindcss/lib/cli.js"), "-c", join(here, "tailwind.config.cjs"),
  "-i", join(here, "tailwind-input.css"),
], { cwd: here, env: { ...process.env, BROWSERSLIST_IGNORE_OLD_DATA: "true" } });
// The CLI's default cssnano colormin rounds translucent palette colors to HSL.
// Level zero removes formatting while preserving the computed RGBA channels.
const CleanCSS = require("clean-css");
const css = new CleanCSS({ level: 0, rebase: false }).minify(compiled.toString() + await fragment("estimator.css"));
if (css.errors.length) throw new Error(css.errors.join("\n"));
const stylesheet = await asset("landing", "css", css.styles);
const lucide = await readFile(join(dirname(require.resolve("lucide/package.json")), "dist/umd/lucide.min.js"));
await writeFile(join(common,"lucide.js"),lucide.toString().replace(/\/\/# sourceMappingURL=.*$/m,""));
const icons = await asset("lucide", "js", lucide);
const portalSource = await fragment("portal.js");
const portal = await asset("portal", "js", portalSource);
await copyFile(join(dirname(require.resolve("lucide/package.json")), "dist/umd/lucide.min.js.map"), join(assets, "lucide.min.js.map"));
await copyFile(require.resolve("lucide/LICENSE"), join(assets, "lucide-LICENSE.txt"));
await cp(join(here, "fonts"), join(assets, "fonts"), { recursive: true });

function wireEntries(html) {
  let page=html;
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
  page=page.replaceAll("99.98% 在线","网关状态").replaceAll("99.98% Online","Gateway status")
    .replace("生产边缘节点实时状态（示例数据）","生产网关状态").replace("Live Edge Node Status (Sample Data)","Production gateway status")
    .replace("所有推理请求走独立隔离网关通道，实时透明结算。","网关健康页提供当前服务状态。")
    .replace("All inference traffic runs on isolated gateway pools with real-time settlement.","The gateway health endpoint reports its current status.")
    .replace("[md.statusR1, md.statusR2, md.statusR3].map(row", "[md.statusR1].map(row")
    .replace('${md.statusOk}', '<a href="https://api.onebridge.site/health" target="_blank" rel="noopener">${state.lang==="zh"?"查看状态":"View status"}</a>');
  page=page.replace("const landLangMenu = document.getElementById('landing-lang-menu');", `const languages=[{code:'zh',label:'简体中文'},{code:'en',label:'English'}];
    const landLangMenu=document.getElementById('landing-lang-menu');
    const template=landLangMenu.querySelector('button').cloneNode(false);
    landLangMenu.replaceChildren(...languages.map(l=>{const b=template.cloneNode(false);b.dataset.landLang=l.code;b.textContent=l.label;return b;}));`);
  page=page.replace("const label = code === 'zh' ? '简体中文' : 'English';","const label=languages.find(l=>l.code===code).label;");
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
  if (kind === "pricing") return priceMain;
  const words = (key) => '<span data-i18n="legal.' + key + '">' + escape(legal[key][lang]) + '</span>';
  const groups = kind === "privacy"
    ? [["pv1", "pv1b"], ["pv2", "pv2b", "pv2c"], ["pv3", "pv3b"], ["pv4", "pv4b"], ["pv5", "pv5b"]]
    : [["tm1", "tm1b"], ["tm2", "creditTerms"], ["tm3", "tm3b"], ["tm4", "tm4b"], ["tm5", "tm5b"]];
  const links = '<p><a class="text-tealcta-700 underline" href="https://developers.google.com/terms/api-services-user-data-policy">' + words("googlePolicy") + '</a> · <a class="text-tealcta-700 underline" href="https://docs.github.com/en/site-policy/privacy-policies/github-general-privacy-statement">' + words("githubPolicy") + "</a></p>";
  const sections = groups.map(([title, ...body]) =>
    '<article class="space-y-4"><h2 class="font-heading text-2xl font-bold text-charcoal-950">' +
    words(title) + '</h2>' + body.map(k => '<p class="prose-measure">' + words(k) + '</p>').join('') +
    (title === "pv2" ? links : '') + '</article>').join('');
  return '<main class="flex-1"><section class="pt-8 pb-16 pl-5 pr-14 sm:pl-8 lg:pr-8">' +
    '<div class="max-w-3xl mx-auto space-y-6 prose-stack"><header class="space-y-4">' +
    '<h1 class="font-heading text-[36px] sm:text-[48px] font-extrabold tracking-[-0.025em] text-charcoal-950 leading-[1.24]">' + words(kind) + '</h1>' +
    '<p class="prose-measure">' + words(kind + "Intro") + '</p><time class="block text-sm text-charcoal-500" datetime="2026-12-13">' +
    words("updated") + '</time></header>' + sections +
    '<article class="space-y-4"><h2 class="font-heading text-2xl font-bold">' + words("support") +
    '</h2><p><a class="text-tealcta-600 hover:underline" href="mailto:superagi.ai@gmail.com">superagi.ai@gmail.com</a></p></article></div></section></main>';
}

function legalPage(kind, lang) {
  const main = layout.match(/<main\b[\s\S]*?<\/main>/)[0];
  let page = replaceOnce(layout, main, legalMain(kind, lang));
  page = page.replace(/href="#(top|why|desktop|pricing|quickstart|faq)"/g, 'href="/#$1"');
  page = page.replace(/<title>[^<]*<\/title>/, '<title>' + escape(legal[kind + "Title"][lang]) + '</title>');
  for (const [attribute, key] of [["name=\"description\"", "Desc"], ["property=\"og:description\"", "Desc"], ["property=\"og:title\"", "Title"], ["name=\"twitter:title\"", "Title"], ["name=\"twitter:description\"", "Desc"]]) {
    page = page.replace(new RegExp('(<meta ' + attribute + ' content=")[^"]*(")'), (_, a, b) => a + escape(legal[kind + key][lang]) + b);
  }
  page = page.replace(/(<(?:link rel="canonical" href|meta property="og:url" content)=")https:\/\/onebridge\.site\/(")/g, '$1' + apex + '/' + kind + '$2');
  const keys = [...page.matchAll(/data-i18n="legal\.([\w]+)"/g)].map(match => match[1]);
  const translations = ["zh", "en"].map((code, i) => {
    const own = Object.fromEntries(keys.map(key => ['legal.' + key, legal[key][i]]));
    own.pageTitle = legal[kind + "Title"][i];
    own.pageDescription = legal[kind + "Desc"][i];
    return 'Object.assign(I18N.' + code + ', ' + JSON.stringify(own).replaceAll('<', '\\u003c') + ');';
  }).join('\n');
  page = replaceOnce(page, '    const state = {', translations + '\n    const state = {');
  // Legal routes share the original navigation, modals, translations and effects.
  // The desktop preview, estimator and FAQ belong to the landing route.
  for (const [name, id] of [["renderFaq", "faq-list"]]) {
    const start = 'function ' + name + '() {';
    page = replaceOnce(page, start, start + "\n      if (!document.getElementById('" + id + "')) return;");
  }
  page = page.replace(/(document\.getElementById\('[^']+'\))\.addEventListener/g, '$1?.addEventListener');
  return page;
}

// Render the shared shell in the requested language even when scripts are disabled.
// Read the same label dictionaries used by the session menu and live chat.
function labels(source, name) {
  const literal = source.match(new RegExp("const " + name + "\\s*=\\s*(\\{[\\s\\S]*?\\n +\\});"));
  if (!literal) throw new Error("Missing public dictionary " + name);
  return require("json5").parse(literal[1]);
}

const navLabels = labels(source, "I18N").en;
const portalLabels = labels(portalSource, "copy");
const footerLabels = labels(portalSource, "footerLabels");

function englishShell(page) {
  const text = (key) => key.startsWith("footer.") ? footerLabels[key.slice(7)][1] : navLabels[key];
  return page
    .replace(/data-zh="[^"]*" data-en="([^"]*)"([^>]*>)[^<]*/g, (_, en, end) => 'data-en="' + en + '"' + end + en)
    .replace(/(data-i18n="((?:nav|footer)\.[^"]+)"[^>]*>)[^<]+/g, (_, start, key) => start + escape(text(key)))
    .replace(/aria-label="[^"]+" data-i18n-aria="([^"]+)"/g, (_, key) =>
      'aria-label="' + escape(text(key)) + '" data-i18n-aria="' + key + '"')
    .replace(/(data-portal-copy="([^"]+)"[^>]*>)[^<]+/g, (_, start, key) => start + escape(portalLabels[key][1]))
    .replace(/(id="lang-toggle-label"[^>]*>)[^<]+/, "$1English")
    .replace(/(id="chat-fab"[^>]*aria-label=")[^"]+/, "$1" + portalLabels.chat[1])
    .replace(/(id="chat-input"[^>]*placeholder=")[^"]+/, "$1Ask a question…")
    .replace('property="og:locale" content="zh_CN"', 'property="og:locale" content="en_US"')
    .replace('property="og:locale:alternate" content="en_US"', 'property="og:locale:alternate" content="zh_CN"');
}

async function policyDocument(page, lang) {
  // The bilingual switcher remains a same-origin script. The HTML itself is monolingual.
  const inline = page.match(/<script>([\s\S]*?)<\/script>/);
  const script = inline[1]
    .replace("lang: 'zh',", "lang: document.documentElement.lang === 'en' ? 'en' : 'zh',")
    .replace("const label=languages.find(l=>l.code===code).label;",
      "const label=state.lang==='en' && code==='zh' ? 'Simplified Chinese' : languages.find(l=>l.code===code).label;");
  const localized = replaceOnce(script, "document.title = I18N[state.lang].pageTitle;", `
      const locale = state.lang === 'en' ? 'en_US' : 'zh_CN';
      document.title = I18N[state.lang].pageTitle;
      document.querySelectorAll('meta[name="description"],meta[property="og:description"],meta[name="twitter:description"]')
        .forEach(meta => meta.content = I18N[state.lang].pageDescription);
      document.querySelectorAll('meta[property="og:title"],meta[name="twitter:title"]')
        .forEach(meta => meta.content = document.title);
      document.querySelector('meta[property="og:locale"]').content = locale;
      document.querySelector('meta[property="og:locale:alternate"]').content = locale === 'en_US' ? 'zh_CN' : 'en_US';`);
  const file = await asset("policy", "js", localized);
  page = replaceOnce(page, inline[0], '<script defer src="' + file + '"></script>');
  page = page.replace(/ *<meta name="keywords"[^>]*>\n/, "")
    .replace("</head>", "<noscript><style>#page-preloader{display:none}</style></noscript></head>");
  return lang ? englishShell(page) : page;
}

function prototypePage(kind, lang) {
  const original = resourceSources[kind];
  const metadata = layout.match(/<script type="application\/ld\+json">[\s\S]*?<\/script>/)[0];
  const url = apex + "/" + kind;
  const title = escape(legal[kind + "Title"][lang]);
  const description = escape(legal[kind + "Desc"][lang]);
  const head = `<meta charset="UTF-8" /><meta name="viewport" content="width=device-width,initial-scale=1" />
  <title>${title}</title><meta name="description" content="${description}" />
  <link rel="canonical" href="${url}" /><meta property="og:url" content="${url}" />
  <meta property="og:title" content="${title}" /><meta property="og:description" content="${description}" />
  <meta property="og:image" content="${apex}/og-cover.png" /><link rel="icon" href="/brand.svg" />
  <link rel="stylesheet" href="/site-assets/fonts/fonts.css" />
  ${metadata}`;
  let page = original.replace(/<head>[\s\S]*?(?=<style>)/, () => "<head>\n" + head + "\n  ");
  page = replaceOnce(page, "</head>", '<link rel="stylesheet" href="' + stylesheet + '" /></head>');
  page = replaceOnce(page, "<!-- public-footer -->", footer);
  page = replaceOnce(page, "<!-- member-menu -->", avatar);
  page = replaceOnce(page, "/* resource controls */", session + "\n" + controls);
  if (kind === "downloads") page = replaceOnce(page, "/* installer publication */", publication);
  return page;
}

for (const lang of [0, 1]) {
  const suffix = lang ? ".en.html" : ".html";
  for (const page of ["index", "privacy", "terms","downloads","guide","pricing"]) {
    let html = page === "index" ? layout : resourceSources[page] ? prototypePage(page, lang) : legalPage(page, lang);
    const canonical = apex + "/" + (page === "index" ? "" : page);
    const alternates = [["zh-CN", "?lang=zh"], ["en", "?lang=en"], ["x-default", ""]]
      .map(([locale, query]) => '<link rel="alternate" hreflang="' + locale + '" href="' + canonical + query + '" />').join("\n");
    html = replaceOnce(html, "</head>", alternates + "\n</head>");
    if (lang) html = replaceOnce(html, '<html lang="zh-CN"', '<html lang="en"');
    if(!html.includes('src="'+icons+'"'))html=html.replace('</head>','<script defer src="'+icons+'"></script></head>');
    html=html.replace('</body>',widget+'<script defer src="'+portal+'"></script></body>');
    if (page === "privacy" || page === "terms") html = await policyDocument(html, lang);
    await writeFile(join(dest, page + suffix), html);
  }
}
const logo = source.match(/function buildLogoSvg\(size\) \{\s*return `\s*(<svg[\s\S]*?<\/svg>)/);
if (!logo) throw new Error("Missing original SVG logo");
await copyFile(join(here,"brand.svg"),join(dest,"brand.svg"));
await copyFile(join(here, "og-cover.png"), join(dest, "og-cover.png"));
await writeFile(join(dest, "sitemap.xml"), (await readFile(join(here, "sitemap-source.xml"), "utf8")).replaceAll(api + "/", apex + "/"));
await writeFile(join(dest, "robots.txt"), "User-agent: *\nAllow: /\nSitemap: " + apex + "/sitemap.xml\n");
