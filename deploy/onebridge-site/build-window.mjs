import {cp,copyFile,mkdir,readFile,writeFile} from "node:fs/promises";
import {execFileSync} from "node:child_process";
import {join,dirname} from "node:path";
import {createRequire} from "node:module";
import {fileURLToPath} from "node:url";
const here=dirname(fileURLToPath(import.meta.url));
const require=createRequire(import.meta.url);
export async function buildWindow(dest) {
  await mkdir(dest,{recursive:true});
  const src=join(here,"window");
  const example = JSON.parse(await readFile(join(src, "session-example.json"), "utf8"));
  const fields = ["source","tool","model","input_tokens","cache_read_tokens","output_tokens","charged_units"];
  if (Object.keys(example).sort().join() !== fields.sort().join() ||
      !["illustration","settled"].includes(example.source) ||
      !["claude_code","codex_cli","workbuddy"].includes(example.tool) ||
      !/^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$/.test(example.model) ||
      !["input_tokens","cache_read_tokens","output_tokens"].every(k => Number.isSafeInteger(example[k]) && example[k] >= 0) ||
      typeof example.charged_units !== "string" || !/^(0|[1-9][0-9]{0,18})$/.test(example.charged_units)) {
    throw Error("Invalid public session receipt");
  }
  if (example.source === "illustration") {
    const {models} = JSON.parse(await readFile(join(here, "reference-prices.json"), "utf8"));
    const band = models.find(model => (model.estimate || model.illustrationOnly) && model.name === example.model)?.bands[0];
    if (!band || example.cache_read_tokens > example.input_tokens) throw Error("Invalid example tariff");
    const counts = [example.input_tokens - example.cache_read_tokens, example.cache_read_tokens, example.output_tokens];
    const rates = [band.input, band.read, band.output];
    const charges = counts.map((count, i) => {
      const [whole, fraction = ""] = String(rates[i]).split(".");
      const divisor = 10n ** BigInt(fraction.length);
      const value = BigInt(count) * BigInt(whole + fraction) * 100n;
      if (value % divisor) throw Error("Example fee must fit the CNY ledger precision");
      return value / divisor;
    });
    if (charges.reduce((sum, n) => sum+n, 0n) !== BigInt(example.charged_units)) throw Error("Example charge differs from published prices");
    example.component_units = charges.map(String);
  }
  await writeFile(join(dest, "session-example.js"), "export default " + JSON.stringify(example) + ";\n");
  const css=execFileSync(process.execPath,[require.resolve("tailwindcss/lib/cli.js"),"-c",join(here,"tailwind.config.cjs"),"-i",join(here,"tailwind-input.css")],{cwd:here,env:{...process.env,ONEBRIDGE_SURFACE:"window/desktop-source.html",BROWSERSLIST_IGNORE_OLD_DATA:"true"}});
  const result=new (require("clean-css"))({level:0,rebase:false}).minify(css.toString());
  if(result.errors.length)throw Error(result.errors.join("\n"));
  await writeFile(join(dest,"utilities.css"),result.styles);
  for(const f of ["index.html","window.js"])await copyFile(join(src,f),join(dest,f));
  await copyFile(join(here,"brand.svg"),join(dest,"brand.svg"));
  await cp(join(here,"fonts"),join(dest,"fonts"),{recursive:true});
  const icons=dirname(require.resolve("lucide/package.json"));
  await writeFile(join(dest,"lucide.js"),(await readFile(join(icons,"dist/umd/lucide.min.js"),"utf8")).replace(/\/\/# sourceMappingURL=.*$/m,""));
  await copyFile(require.resolve("lucide/LICENSE"),join(dest,"lucide-LICENSE.txt"));
}
if(process.argv[1]===fileURLToPath(import.meta.url))await buildWindow(process.argv[2]);
