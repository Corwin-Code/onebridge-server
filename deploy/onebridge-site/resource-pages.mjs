// Values interpolated here come exclusively from checked-in publication data.
export function renderResource(kind, lang, prices, copy) {
  const text = key => '<span data-i18n="legal.'+key+'">'+copy[key][lang]+'</span>';
  const link = (href,caption) => '<a class="text-tealcta-700 underline" href="'+href+'">'+text(caption)+'</a>';
  const card = (title,body) => '<article class="claude-card rounded-3xl p-6 space-y-4"><h2 class="font-heading text-xl font-bold">'+text(title)+'</h2>'+body+'</article>';
  const para = key => '<p class="prose-measure text-charcoal-500">'+text(key)+'</p>';
  let content;
  if (kind === 'guide') {
    content = [
      card('guideAccount',para('accountHelp')+link('https://api.onebridge.site/register','openRegistration')),
      card('guideTools',para('toolsHelp')+link('/downloads','downloads')),
      card('guideUse',para('useHelp')+link('https://api.onebridge.site/dashboard','openConsole')),
      card('guideMoney',para('moneyHelp')+link('/pricing','pricing')),
      card('guideRecovery',para('recoveryHelp')+link('mailto:superagi.ai@gmail.com','support'))
    ].join('');
  } else if (kind === 'downloads') {
    const installers=[['macOS (Universal)','/installers/OneBridge-macOS-universal.dmg'],['Windows (x64)','/installers/OneBridge-windows-x64.msi']];
    const slots=installers.map(([name,url])=>'<div class="claude-well rounded-2xl p-5 space-y-2"><h3 class="font-bold">'+name+'</h3><span data-package-status>'+text('pendingPackage')+'</span><a hidden data-package="'+url+'" download class="text-tealcta-700 underline">'+text('directDownload')+'</a></div>').join('');
    content=card('desktopApp','<div class="grid grid-cols-1 sm:grid-cols-2 gap-4">'+slots+'</div>')+
      card('claudeDesktop','<div class="flex flex-wrap gap-x-5 gap-y-2">'+[
        link('https://claude.ai/api/desktop/darwin/universal/dmg/latest/redirect','macUniversal'),
        link('https://claude.ai/api/desktop/win32/x64/setup/latest/redirect','winX64'),
        link('https://claude.ai/api/desktop/win32/arm64/setup/latest/redirect','winArm64'),
        link('https://apps.microsoft.com/detail/9P6K58THS811','microsoftStore'),
        link('https://claude.com/download','claudeDownloads')
      ].join('')+'</div><p>'+link('https://formulae.brew.sh/cask/claude','macHomebrew')+' · <code>brew install --cask claude</code></p>')+
      card('claudeTool',link('https://code.claude.com/docs/en/setup','officialSetup')+para('claudeAlternative')+'<code>brew install --cask claude-code</code><br><code>winget install Anthropic.ClaudeCode</code>')+
      card('codexTool',link('https://developers.openai.com/codex/app/','desktopApp')+' · '+link('https://developers.openai.com/codex/cli/','officialSetup')+para('codexAlternative')+'<code>npm install -g @openai/codex</code>')+
      card('buddyTool',link('https://www.workbuddy.cn/','officialDownload')+' · '+link('https://www.codebuddy.cn/docs/workbuddy/Download-History','versionArchive'));
  } else {
    const columns=['pricingModel','pricingContext','pricingIn','pricingOut','pricingRead','pricing5m','pricing1h'];
    const table=prices.models.flatMap(m=>m.bands.map(b=>
      '<tr class="border-b border-cream-200"><th scope="row" class="p-3 text-left">'+m.name+'</th>'+
      [b.context,b.input,b.output,b.read,b.write5m,b.write1h].map(v=>'<td class="p-3 whitespace-nowrap">'+(v??'—')+'</td>').join('')+'</tr>')).join('');
    content=para('pricingNote')+'<div class="claude-card rounded-2xl p-4 overflow-x-auto"><table class="w-full text-sm"><thead><tr>'+
      columns.map(k=>'<th scope="col" class="p-3">'+text(k)+'</th>').join('')+'</tr></thead><tbody>'+table+'</tbody></table></div>'+
      para('pricingLimits')+'<p class="text-xs text-charcoal-500">'+prices.asOf+' · CNY / 1M tokens</p>';
  }
  return '<main id="top" class="flex-1"><section class="py-24 sm:py-28 px-5 sm:px-8"><div class="max-w-5xl mx-auto space-y-6"><header class="space-y-4"><h1 class="font-heading text-4xl sm:text-[48px] font-extrabold">'+text(kind)+'</h1>'+para(kind+'Intro')+'</header>'+content+'</div></section></main>';
}
