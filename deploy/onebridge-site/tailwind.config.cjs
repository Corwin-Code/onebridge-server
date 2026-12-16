const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const JSON5 = require("json5");

const source = join(__dirname, process.env.ONEBRIDGE_SURFACE || "landing-source.html");
const html = readFileSync(source, "utf8");
const match = html.match(/<script>\s*tailwind\.config\s*=\s*([\s\S]*?);\s*<\/script>/);
if (!match) throw new Error("Missing prototype Tailwind configuration");
// JavaScript coerces the prototype's numeric palette keys to strings.
const config = JSON5.parse(match[1].replace(/([{,]\s*)(\d+):/g, '$1"$2":'));

const surface = process.env.ONEBRIDGE_SURFACE;
const extra = surface === "console-source.html"
  ? ["console/index.html", "console/console.js","console/management.js","console/commerce.js","console/operator-commerce.js","console/operator-models.js","../../backend/internal/handler/portal_operator.html","public-footer.html","support-widget.html","portal.js"]
  : surface === "window/desktop-source.html" ? ["window/index.html", "window/window.js"] : ["build.mjs", "resource-pages.mjs", "downloads-source.html", "guide-source.html", "public-footer.html","pricing-main.html","member-menu.html","support-widget.html","portal.js"];

module.exports = { ...config, content: [source, ...extra.map((name) => join(__dirname, name))] };
