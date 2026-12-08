// Publication copy and prices are maintained locally.
export function renderResource(kind, lang, prices, copy) {
  const t = key => '<span data-i18n="legal.'+key+'">'+copy[key][lang]+'</span>';
  const para = key => '<p class="prose-measure text-charcoal-500">'+t(key)+'</p>';
  const columns=['pricingModel','pricingContext','pricingIn','pricingOut','pricingRead','pricing5m','pricing1h'];
  const table=prices.models.flatMap(m=>m.bands.map(b=>
    '<tr class="border-b border-cream-200"><th scope="row" class="p-3 text-left">'+m.name+
    (m.catalogOnly?' <small class="whitespace-nowrap font-normal text-charcoal-500">'+t('plannedRate')+'</small>':'')+'</th>'+
    [b.contextKey?t(b.contextKey):b.context,b.input,b.output,b.read,b.write5m,b.write1h].map(v=>'<td class="p-3 whitespace-nowrap">'+(v??'—')+'</td>').join('')+'</tr>')).join('');
  const content=para('pricingNote')+'<div class="claude-card rounded-2xl p-4 overflow-x-auto"><table class="w-full text-sm"><thead><tr>'+
    columns.map(k=>'<th scope="col" class="p-3">'+t(k)+'</th>').join('')+'</tr></thead><tbody>'+table+'</tbody></table></div>'+
    para('pricingLimits')+'<p class="text-xs text-charcoal-500">'+prices.asOf+' · CNY / 1M tokens</p>';
  return '<main id="top" class="flex-1"><section class="py-24 sm:py-28 px-5 sm:px-8"><div class="max-w-6xl mx-auto space-y-10"><header class="space-y-4"><h1 class="font-heading text-4xl sm:text-[48px] font-extrabold">'+t(kind)+'</h1>'+para(kind+'Intro')+'</header>'+content+'</div></section></main>';
}
