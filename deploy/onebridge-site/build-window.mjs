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
  const counts = ["input_tokens","cache_read_tokens","output_tokens"];
  if (Object.keys(example).length !== counts.length ||
      !counts.every(k => Number.isSafeInteger(example[k]) && example[k] >= 0) ||
      example.cache_read_tokens > example.input_tokens) throw Error("Invalid example token counts");
  await writeFile(join(dest, "session-example.js"), "export default " + JSON.stringify(example) + ";\n");
  const css=execFileSync(process.execPath,[require.resolve("tailwindcss/lib/cli.js"),"-c",join(here,"tailwind.config.cjs"),"-i",join(here,"tailwind-input.css")],{cwd:here,env:{...process.env,ONEBRIDGE_SURFACE:"window/desktop-source.html",BROWSERSLIST_IGNORE_OLD_DATA:"true"}});
  const result=new (require("clean-css"))({level:0,rebase:false}).minify(css.toString());
  if(result.errors.length)throw Error(result.errors.join("\n"));
  await writeFile(join(dest,"utilities.css"),result.styles);
  for(const f of ["index.html","window.js","native.css"])await copyFile(join(src,f),join(dest,f));
  await copyFile(join(here,"brand.svg"),join(dest,"brand.svg"));
  await cp(join(here,"fonts"),join(dest,"fonts"),{recursive:true});
  const icons=dirname(require.resolve("lucide/package.json"));
  await writeFile(join(dest,"lucide.js"),(await readFile(join(icons,"dist/umd/lucide.min.js"),"utf8")).replace(/\/\/# sourceMappingURL=.*$/m,""));
  await copyFile(require.resolve("lucide/LICENSE"),join(dest,"lucide-LICENSE.txt"));
}
if(process.argv[1]===fileURLToPath(import.meta.url))await buildWindow(process.argv[2]);
