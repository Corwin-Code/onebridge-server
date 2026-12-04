const { readFileSync } = require("node:fs");
const { join } = require("node:path");
const JSON5 = require("json5");

const source = join(__dirname, "landing-source.html");
const html = readFileSync(source, "utf8");
const match = html.match(/<script>\s*tailwind\.config\s*=\s*([\s\S]*?);\s*<\/script>/);
if (!match) throw new Error("Missing prototype Tailwind configuration");
// JavaScript coerces the prototype's numeric palette keys to strings.
const config = JSON5.parse(match[1].replace(/^(\s*)(\d+):/gm, '$1"$2":'));

module.exports = { ...config, content: [source] };
