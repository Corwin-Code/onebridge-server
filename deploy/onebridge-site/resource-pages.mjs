// Publication copy and prices are maintained locally.
export function renderResource(kind, lang, prices, copy) {
  const t = key => '<span data-i18n="legal.'+key+'">'+copy[key][lang]+'</span>';
  const link = (href,key) => '<a class="text-tealcta-700 underline" href="'+href+'">'+t(key)+'</a>';
  const para = key => '<p class="prose-measure text-charcoal-500">'+t(key)+'</p>';
  const heading = key => '<h2 class="font-heading text-2xl font-bold">'+t(key)+'</h2>';
  const cardClass = 'claude-card min-w-0 rounded-3xl p-5 sm:p-6 space-y-4';
  let content;
  if (kind === 'guide') {
    const sections = [
      ['account','guideAccount','accountHelp','https://api.onebridge.site/register','openRegistration'],
      ['tools','guideTools','toolsHelp','/downloads','downloads'],
      ['usage','guideUse','useHelp','https://api.onebridge.site/dashboard','openConsole'],
      ['payments','guideMoney','moneyHelp','/pricing','pricing'],
      ['recovery','guideRecovery','recoveryHelp','mailto:superagi.ai@gmail.com','support']
    ];
    const toc = sections.map(([id,title])=>'<a href="#'+id+'" class="block rounded-lg px-3 py-2 text-charcoal-700 hover:bg-cream-100 hover:text-tealcta-700">'+t(title)+'</a>').join('');
    const options = sections.map(([id,title])=>'<option value="'+id+'" data-i18n="legal.'+title+'">'+copy[title][lang]+'</option>').join('');
    const body = sections.map(([id,title,description,url,action])=>'<article id="'+id+'" class="scroll-mt-36 space-y-5 border-b border-cream-200 pb-9">'+heading(title)+para(description)+link(url,action)+'</article>').join('');
    content = '<div class="grid items-start gap-8 lg:grid-cols-[14rem_minmax(0,1fr)] lg:gap-16"><aside id="guide-contents" class="sticky top-16 z-10 bg-cream-50 py-2 lg:top-24 lg:py-0"><nav class="hidden lg:block border-l border-cream-300 pl-3 space-y-1" aria-label="'+copy.contents[lang]+'">'+toc+'</nav><label class="flex items-center gap-3 lg:hidden">'+t('contents')+'<select id="guide-select" class="min-w-0 flex-1 rounded-lg border border-cream-300 bg-white p-2">'+options+'</select></label></aside><div class="space-y-10 min-w-0 max-w-[68ch]">'+body+'</div></div>';
  } else if (kind === 'downloads') {
    const packages = [['mac','macOS (Universal)','OneBridge-macOS-universal.dmg'],['win','Windows (x64)','OneBridge-windows-x64.exe']];
    const osOptions = packages.map(([id,title])=>'<option value="'+id+'">'+title+'</option>').join('');
    const slots = packages.map(([id,title,file])=>'<div data-installer-os="'+id+'" hidden class="space-y-2"><p data-package-status class="text-sm text-charcoal-500">'+title+' · '+t('pendingPackage')+'</p><a hidden download data-package="/installers/'+file+'" class="btn-primary inline-flex whitespace-nowrap rounded-xl px-5 py-2 font-semibold">'+t('directDownload')+'</a></div>').join('');
    const commands = cmds => cmds.map(([name,command])=>'<div class="claude-well rounded-xl p-3 space-y-2"><div class="flex items-center justify-between gap-2 text-xs"><span class="font-medium">'+name+'</span><button type="button" data-copy-command class="text-tealcta-700">'+t('copyCommand')+'</button></div><code class="block break-all text-sm leading-relaxed">'+command+'</code></div>').join('');
    const desktopLinks = [
      ['https://claude.ai/api/desktop/darwin/universal/dmg/latest/redirect','macUniversal'],
      ['https://claude.ai/api/desktop/win32/x64/setup/latest/redirect','winX64'],
      ['https://claude.ai/api/desktop/win32/arm64/setup/latest/redirect','winArm64'],
      ['https://apps.microsoft.com/detail/9P6K58THS811','microsoftStore'],['https://claude.com/download','claudeDownloads'],
      ['https://formulae.brew.sh/cask/claude','macHomebrew']
    ].map(([url,key])=>link(url,key)).join('');
    const tools = [
      ['claudeTool',link('https://code.claude.com/docs/en/setup','officialSetup')+commands([['macOS','brew install --cask claude-code'],['Windows','winget install Anthropic.ClaudeCode'],[t('npmMirror'),'npm install -g @anthropic-ai/claude-code --registry=https://registry.npmmirror.com']])],
      ['codexTool',link('https://developers.openai.com/codex/app/','codexDesktopApp')+' · '+link('https://developers.openai.com/codex/cli/','officialSetup')+commands([['npm','npm install -g @openai/codex'],[t('npmMirror'),'npm install -g @openai/codex --registry=https://registry.npmmirror.com']])],
      ['buddyTool',para('buddyLocal')+link('https://www.workbuddy.cn/','officialDownload')+' · '+link('https://www.codebuddy.cn/docs/workbuddy/Download-History','versionArchive')+commands([
        ['macOS · Apple Silicon', 'curl -fLO https://acc-1258344699.cos.ap-guangzhou.myqcloud.com/workbuddy/saas/darwin-arm64/WorkBuddy-darwin-arm64-5.11.3.43806934-ecace0f7.dmg'],
        ['macOS · Intel', 'curl -fLO https://acc-1258344699.cos.ap-guangzhou.myqcloud.com/workbuddy/saas/darwin-x64/WorkBuddy-darwin-x64-5.11.3.43806934-ecace0f7.dmg'],
        ['Windows · x64','curl.exe -fLO https://acc-1258344699.cos.ap-guangzhou.myqcloud.com/workbuddy/saas/win32-x64-user/WorkBuddy-win32-x64-user-5.11.3.43806934-ecace0f7.exe']
      ])]
    ];
    content = '<article id="primary-download" class="claude-card rounded-3xl p-6 sm:p-9 grid items-center gap-6 sm:grid-cols-2"><div class="space-y-3"><img width="38" height="38" src="/brand.svg" loading="lazy" alt="OneBridge">'+heading('desktopApp')+'</div><div class="space-y-3"><label class="flex items-center gap-3">'+t('osSelect')+'<select id="installer-os" class="rounded-lg border border-cream-300 bg-white p-2"><option value="">—</option>'+osOptions+'</select></label>'+slots+'</div></article>'+
      '<section class="space-y-5">'+heading('companion')+'<div id="companion-tools" class="grid grid-cols-1 lg:grid-cols-3 gap-5">'+tools.map(([name,body])=>'<article class="'+cardClass+'"><h3 class="font-heading text-xl font-bold">'+t(name)+'</h3>'+body+'</article>').join('')+'</div></section>'+
      '<details id="claude-desktop-download" class="claude-well rounded-2xl p-5"><summary class="font-semibold cursor-pointer">'+t('claudeDesktop')+'</summary><div class="mt-4 flex flex-wrap gap-x-5 gap-y-2">'+desktopLinks+'</div>'+commands([['macOS','brew install --cask claude']])+'</details><p id="copy-feedback" role="status" class="text-sm text-tealcta-700"></p>';
  } else {
    const columns=['pricingModel','pricingContext','pricingIn','pricingOut','pricingRead','pricing5m','pricing1h'];
    const table=prices.models.flatMap(m=>m.bands.map(b=>
      '<tr class="border-b border-cream-200"><th scope="row" class="p-3 text-left">'+m.name+'</th>'+
      [b.context,b.input,b.output,b.read,b.write5m,b.write1h].map(v=>'<td class="p-3 whitespace-nowrap">'+(v??'—')+'</td>').join('')+'</tr>')).join('');
    content=para('pricingNote')+'<div class="claude-card rounded-2xl p-4 overflow-x-auto"><table class="w-full text-sm"><thead><tr>'+
      columns.map(k=>'<th scope="col" class="p-3">'+t(k)+'</th>').join('')+'</tr></thead><tbody>'+table+'</tbody></table></div>'+
      para('pricingLimits')+'<p class="text-xs text-charcoal-500">'+prices.asOf+' · CNY / 1M tokens</p>';
  }
  return '<main id="top" class="flex-1"><section class="py-24 sm:py-28 px-5 sm:px-8"><div class="max-w-6xl mx-auto space-y-10"><header class="space-y-4"><h1 class="font-heading text-4xl sm:text-[48px] font-extrabold">'+t(kind)+'</h1>'+para(kind+'Intro')+'</header>'+content+'</div></section></main>';
}
