// Uses only the public catalog delivered by portal.js. All volumes are in
// millions. The input slider includes cache hits, output is additional.
const estimator = (() => {
  const root = document.getElementById('monthly-cost');
  if (!root) return null;
  const id = name => document.getElementById(name);
  const text = (zh, en) => state.lang === 'zh' ? zh : en;
  const money = amount => '¥' + amount.toFixed(2);
  const tools = {claude_code: 'Claude Code', codex_cli: 'Codex', workbuddy: 'WorkBuddy'};
  const scenarios = [
    {m: 3, out: 0.3, c: 60, plan: 20},
    {m: 12, out: 1.2, c: 75, plan: 100},
    {m: 60, out: 6, c: 85, plan: 200}
  ];
  let prices = [], status = 'loading', tool = '', model = '', plan = 100, scenario = 1;
  const fields = ['m', 'out', 'c', 'fx'];
  const slider = field => id('calc-' + field + '-slider');
  const select = (group, key, value) => {
    for (const button of group.querySelectorAll('button')) {
      button.setAttribute('aria-pressed', String(button.dataset[key] === String(value)));
    }
  };
  function option(key, value, label, disabled = false) {
    const el = document.createElement('button');
    el.type = 'button';
    el.dataset[key] = value;
    el.textContent = label;
    el.disabled = disabled;
    return el;
  }

  function refresh() {
    const available = Object.keys(tools).filter(t => prices.some(p => p.tools.includes(t)));
    if (!available.includes(tool)) tool = available[0] || '';
    const matches = prices.filter(p => p.tools.includes(tool));
    if (!matches.some(p => p.model_id === model)) model = matches[0]?.model_id || '';
    id('estimate-tools').replaceChildren(...Object.entries(tools).map(([key, name]) =>
      option('tool', key, name, !available.includes(key))));
    const group = id('estimate-models');
    if (matches.length) {
      group.replaceChildren(...matches.map(p => option('model', p.model_id, p.display_name || p.model_id)));
    } else {
      const message = status === 'ready' ? text('精选模型接入中', 'Selected models coming soon')
        : status === 'error' ? text('价目暂时无法加载', 'Prices unavailable') : text('正在加载价目…', 'Loading prices…');
      const title = document.createElement('span');
      title.textContent = message;
      group.replaceChildren(title, option('catalogChat', '', text('在线咨询', 'Live chat')));
    }
    calculate();
  }

  function calculate() {
    select(id('estimate-tools'), 'tool', tool);
    select(id('estimate-models'), 'model', model);
    select(root.querySelector('.ob-plans'), 'plan', plan);
    select(root.querySelector('.ob-presets'), 'scenario', scenario);
    const [volume, output, hit, rate] = fields.map(field => Number(slider(field).value));
    for (const [i, value] of [volume + 'M', output + 'M', hit + '%', money(rate)].entries()) {
      id('calc-' + fields[i] + '-val').textContent = value;
    }
    id('estimate-summary').textContent = volume + 'M / ' + output + 'M · ' + hit + '%';
    const price = prices.find(p => p.model_id === model);
    const line = id('estimate-prices');
    line.hidden = !price;
    if (!price) {
      for (const key of ['res-ours', 'res-saved', 'res-official']) id(key).textContent = '—';
      for (const key of ['estimate-prices','res-detail','estimate-note']) id(key).textContent = '';
      return;
    }
    const rates = [price.input_price_cny, price.cache_read_price_cny, price.output_price_cny];
    line.textContent = text(['输入', '缓存读取', '输出'], ['Input', 'Cache read', 'Output'])
      .map((label, i) => label + ' ¥' + rates[i]).join(' · ') + text(' / 百万 Token', ' / 1M tokens');
    const [input, read, write] = rates.map(Number);
    const cached = volume * hit / 100;
    const total = (volume - cached) * input + cached * read + output * write;
    const saved = cached * (input - read);
    const delta = plan * rate - total;
    const difference = amount => (amount >= 0 ? text('省 ', 'Save ') : text('多付 ', 'Extra ')) + money(Math.abs(amount));
    id('res-ours').textContent = money(total * 0.8) + ' – ' + money(total * 1.2);
    id('res-detail').textContent = text('按当前用量 ', 'At this usage ') + money(total) + text(' / 月', ' / month');
    id('res-official').textContent = difference(delta) + ' · ' + (Math.abs(delta) / (plan * rate) * 100).toFixed(1) + '%';
    id('res-saved').textContent = saved < 0 ? difference(saved) : money(saved);
    const more = price.price_bands || price.time_prices;
    id('estimate-note').textContent = text(
      '用量按 ±20% 浮动。按示例汇率 $1 ≈ ' + money(rate) + ' 对比月费，不比较权益。缓存节省以相同输入全部未命中为基准。缓存写入另计。' +
        (more ? '按价目表所列单价估算，长提示词和加价时段的价格另计。' : ''),
      'Range assumes ±20% usage. At $1 ≈ ' + money(rate) + ', compare spend only, not plan benefits. Cache savings assume the same input without hits. Cache writes are extra.' +
        (more ? ' Uses the rates in the price table; long prompts and peak hours are priced separately.' : ''));
  }

  root.addEventListener('click', event => {
    const button = event.target.closest('button');
    if (!button) return;
    const d = button.dataset;
    if (d.tool) {
      tool = d.tool;
      refresh();
      id('estimate-tools').querySelector('[aria-pressed="true"]')?.focus({preventScroll:true});
      return;
    }
    if (d.scenario != null) {
      scenario = Number(d.scenario);
      const preset = scenarios[scenario];
      for (const key of ['m','out','c']) slider(key).value = preset[key];
      plan = preset.plan;
    }
    if (d.plan) plan = Number(d.plan);
    if (d.model) model = d.model;
    calculate();
  });
  root.addEventListener('input', event => {
    if (event.target !== slider('fx')) scenario = -1;
    calculate();
  });
  window.addEventListener('onebridge-pricing', ({detail}) => {
    status = detail ? 'ready' : 'error';
    prices = (detail?.items || []).filter(p => p.model_id && Array.isArray(p.tools) &&
      [p.input_price_cny,p.cache_read_price_cny,p.output_price_cny]
        .every(n => n != null && n !== '' && Number.isFinite(Number(n)) && Number(n) >= 0));
    refresh();
  });

  id('desktop').addEventListener('click', event => {
    const button = event.target.closest('button');
    if (!button) return;
    const {scene, shot} = button.dataset;
    if (scene != null) {
      select(button.parentElement, 'scene', scene);
      for (const el of id('desktop').querySelectorAll('.ob-scene')) el.hidden = el.id !== 'scene-' + scene;
    }
    if (shot) {
      select(button.parentElement, 'shot', shot);
      for (const el of button.closest('.ob-scene').querySelectorAll('figure')) el.hidden = el.dataset.view !== shot;
    }
  });
  return {refresh};
})();
