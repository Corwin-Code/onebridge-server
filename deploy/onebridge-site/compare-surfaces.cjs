const fs=require('node:fs'),path=require('node:path'),http=require('node:http'),crypto=require('node:crypto');
const {parseArgs}=require('node:util');
const {values:args}=parseArgs({options:Object.fromEntries(['site','desktop','out','reference-runtime','browser','entrypoints'].map(k=>[k,{type:'string'}]))});
for(const key of ['site','desktop','out','reference-runtime','browser'])if(!args[key])throw Error('Missing --'+key);
const ss=__dirname,d=path.resolve(args.out),site=path.resolve(args.site),desk=path.resolve(args.desktop);
fs.mkdirSync(d,{recursive:true});
const {chromium}=require('playwright-core'),{PNG}=require('pngjs');
const references={landing:'landing-source.html',console:'console-source.html',desktop:'window/desktop-source.html'};
const fontCss=fs.readFileSync(path.join(ss,'fonts/fonts.css'),'utf8').replaceAll('url(','url(http://127.0.0.1:PORT/site-assets/fonts/');
const fixture={role:'user',isAdmin:true,summary:{recent_usage:[]},profile:{routes:[],topup_products:[]},ops:{daily:[],wallets:[],channels:[]}};
const types={'.js':'application/javascript','.css':'text/css','.html':'text/html','.svg':'image/svg+xml','.png':'image/png','.woff2':'font/woff2'};
const server=http.createServer((req,res)=>{
 const u=new URL(req.url,'http://localhost');let f;
 if(u.pathname==='/test-console'){
 const role=u.searchParams.get('role')==='admin'?'admin':'user';
 res.setHeader('content-type','text/html');
 res.end('<style>*{margin:0}iframe{width:100vw;height:100vh;border:0;display:block}</style><iframe title="OneBridge" id="f" src="/site-assets/console/index.html"></iframe><script>f.onload=()=>{let c=new MessageChannel();c.port1.onmessage=({data})=>{if(data.name==="ready")c.port1.postMessage({snapshot:'+JSON.stringify({...fixture,role})+'});};f.contentWindow.postMessage("onebridge-console",location.origin,[c.port2]);};</script>');return;
 }
 if(u.pathname.startsWith('/ref/'))f=path.join(ss,references[u.pathname.slice(5)]||'');
 else if(u.pathname.startsWith('/desktop/')) f=path.join(desk,u.pathname.replace(/^\/desktop\//,'')||'index.html');
 else f=path.join(site,u.pathname==='/'?'index.html':u.pathname);
 if(!fs.existsSync(f)||!fs.statSync(f).isFile()){res.writeHead(404);res.end();return;}
 res.setHeader('content-type',types[path.extname(f)]||'application/octet-stream');fs.createReadStream(f).pipe(res);
});
(async()=>{await new Promise(r=>server.listen(0,'127.0.0.1',r));const port=server.address().port,base='http://127.0.0.1:'+port;
 const br=await chromium.launch({executablePath:args.browser,headless:true});const errors=[],result=[];
 try{
 for(const [width,height] of [[1440,900],[390,844]]){
  const context=await br.newContext({viewport:{width,height},locale:'zh-CN',colorScheme:'light',reducedMotion:'reduce',deviceScaleFactor:1});
  await context.route(/^https:\/\/(cdn\.tailwindcss\.com|unpkg\.com|cdn\.jsdelivr\.net|fonts\.googleapis\.com|fonts\.gstatic\.com)\//,route=>{
   const u=route.request().url(); if(u.includes('fonts.googleapis.com'))return route.fulfill({body:fontCss.replaceAll('PORT',port),contentType:'text/css'});
   if(u.includes('fonts.gstatic.com'))return route.abort();
   const f=u.includes('tailwind')?args['reference-runtime']:u.includes('chart.js')?path.join(site,'site-assets/console/chart.js'):path.join(site,'site-assets/window/lucide.js');
   return route.fulfill({body:fs.readFileSync(f),contentType:'application/javascript'});});
  for(const surface of ['landing','desktop','console','admin']){
   const files=[];
   for(const ref of [true,false]){
    const p=await context.newPage();await p.addInitScript(()=>{localStorage.clear();});p.on('pageerror',e=>errors.push([width,surface,ref,e.message]));
    const url=ref?base+'/ref/'+(surface==='admin'?'console':surface):base+({landing:'/',desktop:'/desktop/window/index.html',console:'/test-console',admin:'/test-console?role=admin'})[surface];
    await p.goto(url);let frame=p;
    if(surface==='admin'&&ref)await p.locator('#role-admin').click();
    if(!ref&&['console','admin'].includes(surface)){await p.frameLocator('iframe').locator('main article').first().waitFor();frame=p.frames()[1];}
    await frame.evaluate(async()=>{await document.fonts.ready;await Promise.all(document.getAnimations().filter(a=>Number.isFinite(a.effect?.getTiming().iterations)).map(a=>a.finished.catch(()=>{})));});
    const sels=surface==='landing'?['header','#desktop','#why','#pricing','footer']:surface==='desktop'?['#desktop-window']:[ '#console-root'];
    const shots={};for(const [idx,sel] of sels.entries()){
     const loc=frame.locator(sel).first();if(!await loc.count())continue;
     if(idx>0)await loc.evaluate(el=>el.scrollIntoView({behavior:'instant',block:'start'}));
     await frame.evaluate(async()=>{await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)));await Promise.all(document.getAnimations().filter(a=>Number.isFinite(a.effect?.getTiming().iterations)).map(a=>a.finished.catch(()=>{})));});
     const name=[surface,width,ref?'original':'candidate',sel.replace('#','')].join('-')+'.png';
     await p.screenshot({path:path.join(d,name),animations:'disabled'});shots[sel]=name;
    }
    if(ref && args.entrypoints && surface!=='landing'){
      const role=surface==='desktop'?'native':surface==='console'?'user':'admin';
      const attr=role==='native'?'data-tab':role==='admin'?'data-a-tab':'data-u-tab';
      const tabs=role==='native'?['tools','billing','devices','professional']:role==='admin'?['profit','pool','routing','users','sync','tickets']:['overview','ledger','keys','tariffs','referral'];
      for(const tab of tabs){
        if(tab==='professional'){await frame.locator('#d-mode-pro').click();await frame.locator('[data-tab="providers"]').click();}
        else await frame.locator('['+attr+'="'+tab+'"]').click();
        await frame.evaluate(async()=>{await document.fonts.ready;await Promise.all(document.getAnimations().filter(a=>Number.isFinite(a.effect?.getTiming().iterations)).map(a=>a.finished.catch(()=>{})));});
        const raw=await p.screenshot({animations:'disabled'}), filename=[role,width,tab].join('-')+'.png';
        fs.writeFileSync(path.join(d,'source-'+filename),raw);
        const a=PNG.sync.read(raw),b=PNG.sync.read(fs.readFileSync(path.join(args.entrypoints,filename)));
        if(a.width!==b.width||a.height!==b.height)throw Error('Viewport mismatch');
        let changed=0;for(let i=0;i<a.data.length;i+=4)if(a.data.readUInt32LE(i)!==b.data.readUInt32LE(i))changed++;
        result.push({surface:role+'-entry',width,height,section:tab,changed_pixels:changed,total:width*height});
      }
    }
    if(!ref){
     const id=surface==='desktop'?'#d-lang':'#btn-lang-toggle';await frame.locator(id).click();
     const l=frame.locator('[data-set-lang="en"],[data-web-lang="en"],[data-land-lang="en"]').first();await l.click();
     if(await frame.locator('html').getAttribute('lang')!=='en')throw Error(surface+' language did not change');
     await frame.locator(id).click();await p.keyboard.press('Escape');
     if(await l.isVisible())throw Error(surface+' Escape did not close menu');
     if(surface==='desktop'){await frame.locator('#d-mode-pro').click();await frame.locator('#d-cfg-wb').click();if(!await frame.locator('pre').textContent().then(t=>t.includes('/v1/chat/completions')))throw Error('WorkBuddy preview');}
     if(surface==='landing'){
       await frame.locator('#desktop').evaluate(el=>el.scrollIntoView({block:'start',behavior:'instant'}));
       const preview=frame.frameLocator('#desktop-example');
       await preview.locator('[data-tab=billing]').click();
       await preview.locator('[data-request]').waitFor();
       await preview.locator('[data-tab=tools]').click();
       await preview.getByRole('heading',{name:'WorkBuddy'}).waitFor();
     }
    }
    files.push(shots);await p.close();
   }
   for(const sel of Object.keys(files[0])){const a=PNG.sync.read(fs.readFileSync(path.join(d,files[0][sel]))),b=PNG.sync.read(fs.readFileSync(path.join(d,files[1][sel])));let changed=0;for(let i=0;i<a.data.length;i+=4){if(a.data.readUInt32LE(i)!==b.data.readUInt32LE(i))changed++;}result.push({surface,width,height,section:sel,changed_pixels:changed,total:width*height});}
  }await context.close();}
 }finally{fs.writeFileSync(path.join(d,'pixels.json'),JSON.stringify({result,errors},null,2));await br.close();server.close();}
 if(errors.length){console.log(errors);process.exitCode=1;}console.log(result.length+' comparisons');
})().catch(e=>{console.error(e.message);process.exit(1)});
