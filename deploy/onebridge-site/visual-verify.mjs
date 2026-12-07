import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { parseArgs } from "node:util";
import { chromium } from "playwright-core";
import { PNG } from "pngjs";

const { values: args } = parseArgs({ options: Object.fromEntries(
  ["reference", "target", "out", "browser"].map(name => [name, { type: "string" }])
) });
for (const name of ["reference", "target", "out", "browser"]) {
  if (!args[name]) throw Error("Missing --" + name);
}
const viewports = [{ width: 1440, height: 900 }, { width: 390, height: 844 }];
const origin = new URL(args.target).origin;
const out = resolve(args.out);
const browser = await chromium.launch({ executablePath: args.browser, headless: true });
const sha256 = (b) => createHash("sha256").update(b).digest("hex");
const report = { reference_sha256: sha256(await readFile(args.reference)), target: args.target, browser: browser.version(), frames: [] };

async function settle(page) {
  await page.evaluate(async () => {
    const frame = () => new Promise(done => requestAnimationFrame(done));
    await frame(); await frame(); await document.fonts.ready;
    for (const anim of document.getAnimations()) {
      if (anim.effect.getComputedTiming().endTime === Infinity) {
        anim.pause(); anim.currentTime = 200;
      }
    }
    await Promise.allSettled(document.getAnimations().filter(a => a.playState === "running" && Number.isFinite(a.effect.getComputedTiming().endTime)).map(a => a.finished));
    await Promise.all([...document.images].filter(i => {
      const r = i.getBoundingClientRect(); return r.bottom > 0 && r.top < innerHeight;
    }).map(i => i.decode()));
    await document.fonts.ready; await frame(); await frame();
  });
}

async function capture(side, url, viewport) {
  const context = await browser.newContext({ viewport, deviceScaleFactor: 1, locale: "zh-CN", colorScheme: "light", reducedMotion: "no-preference" });
  try {
    const page = await context.newPage();
    const errors = [], assets = new Set();
    page.on("pageerror", e => errors.push(e.message));
    page.on("console", msg => { if (msg.type() === "error") errors.push(msg.text()); });
    page.on("requestfailed", req => errors.push(req.url() + " " + req.failure()?.errorText));
    page.on("response", res => {
      if (res.status() >= 400) errors.push(res.url() + " HTTP " + res.status());
      if (res.url().startsWith("http")) assets.add(new URL(res.url()).origin);
    });
    await page.goto(url, { waitUntil: "load", timeout: 90000 });
    await page.waitForFunction(() => document.querySelector("#page-preloader")?.classList.contains("is-done")
      && (document.querySelector("#desktop-mockup svg.lucide") || document.querySelector("#desktop-mockup [data-scenario]")) && document.querySelector("[data-faq-idx]"));
    await page.mouse.move(0, 0);
    await settle(page);
    const directory = join(out, side, viewport.width + "x" + viewport.height);
    await mkdir(directory, { recursive: true });
    const positions = await page.evaluate(() => {
      const rect = sel => {
        const r=document.querySelector(sel).getBoundingClientRect();
        return {top: Math.round(r.top + scrollY), bottom: Math.ceil(r.bottom + scrollY)};
      };
      const full = document.documentElement.scrollHeight, header = document.querySelector("#site-header").offsetHeight;
      const view = innerHeight, max = Math.max(0, full - view);
      const positions = [{ name: "hero", y: 0 }];
      for (const [name, sel] of [["desktop", "#desktop"], ["bento", "#why"], ["estimator", "#pricing"]]) {
        const r = rect(sel);
        let y = Math.min(max, Math.max(0, r.top - header));
        let i = 1;
        positions.push({name, y});
        while (y + view < r.bottom && y < max) {
          y = Math.min(y + view - header, max, r.bottom - view);
          positions.push({name: name + "-" + (++i), y});
        }
      }
      positions.push({name: "footer", y:max});
      return positions;
    });
    for (const { name, y } of positions) {
      await page.evaluate(y => window.scrollTo({top:y,behavior:"instant"}), y);
      // The observer runs after layout. Give its longest staggered transition a
      // chance to start before waiting on the browser's animation promises.
      await page.waitForTimeout(900);
      await settle(page);
      const options = { animations: "allow", caret: "hide", timeout: 30000 };
      let previous = await page.screenshot(options);
      let stable = false;
      for (let attempt = 0; attempt < 6; attempt++) {
        await page.waitForTimeout(120);
        const next = await page.screenshot(options);
        if (previous.equals(next)) { stable = true; break; }
        previous = next;
      }
      assert.ok(stable, side + " did not settle at " + name);
      await writeFile(join(directory, name + ".png"), previous);
    }
    assert.deepEqual(errors, [], side + " resource or browser errors");
    if (side === "candidate") assert.deepEqual([...assets], [origin], "Production must load only local resources");
    else assert.ok(["https://cdn.tailwindcss.com", "https://unpkg.com", "https://fonts.googleapis.com", "https://fonts.gstatic.com"].every(o=>assets.has(o)), "Original runtime resources were not loaded");
    return {positions,directory};
  } finally { await context.close(); }
}

function diff(a, b) {
  assert.equal(a.width,b.width); assert.equal(a.height,b.height);
  let changed=0, left=a.width,top=a.height,right=-1,bottom=-1;
  const result = new PNG({width:a.width,height:a.height});
  for (let i=0;i<a.data.length;i+=4) {
    const different=[0,1,2,3].some(c=>a.data[i+c]!==b.data[i+c]);
    if (!different) continue;
    const x=(i/4)%a.width,y=Math.floor(i/4/a.width);
    changed++;left=Math.min(left,x);right=Math.max(right,x);top=Math.min(top,y);bottom=Math.max(bottom,y);
    result.data[i]=255;result.data[i+2]=180;result.data[i+3]=255;
  }
  return {changed, bounds:changed?[left,top,right,bottom]:null, result};
}

try {
  await mkdir(out,{recursive:true});
  for (const v of viewports) {
    const reference=await capture("original",pathToFileURL(resolve(args.reference)).href,v);
    const candidate=await capture("candidate",args.target,v);
    for (const {name,y} of reference.positions) {
      const other = candidate.positions.find(p=>p.name===name);
      if (!other) throw Error("Missing viewport tile "+name);
      const filename = name + ".png";
      const a=PNG.sync.read(await readFile(join(reference.directory,filename)));
      const b=PNG.sync.read(await readFile(join(candidate.directory,filename)));
      const {changed,bounds,result}=diff(a,b);
      if(changed) await writeFile(join(candidate.directory,name+".diff.png"),PNG.sync.write(result));
      report.frames.push({viewport:v.width+"x"+v.height,name,reference_y:y,candidate_y:other.y,changed_pixels:changed,bounds});
    }
    assert.equal(candidate.positions.length,reference.positions.length,"Viewport tile count changed");
  }
  await writeFile(join(out,"comparison.json"),JSON.stringify(report,null,2)+"\n");
  const failures=report.frames.filter(f=>f.changed_pixels||f.reference_y!==f.candidate_y);
  console.log(JSON.stringify({pairs:report.frames.length,failures,changed_pixels:report.frames.reduce((n,f)=>n+f.changed_pixels,0)}));
  if(failures.length) process.exitCode=1;
} finally { await browser.close(); }
