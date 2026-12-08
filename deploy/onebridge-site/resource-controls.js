const langMenu = document.getElementById('lang-menu');
const languageButton = document.getElementById('btn-lang');
const query = new URL(location.href);
const requested = query.searchParams.get('lang');
let preferred;
try { preferred = localStorage.getItem('ob_landing_lang'); } catch {}
state.lang = [requested, preferred, document.documentElement.lang].find(code => ['en','zh'].includes(code)) || 'zh';

if (requested === 'en' || requested === 'zh') {
  try { localStorage.setItem('ob_landing_lang', requested); } catch {}
}

function setMenu(open) {
  langMenu.classList.toggle('hidden', !open);
  languageButton.setAttribute('aria-expanded', String(open));
}
languageButton.addEventListener('click', () => setMenu(langMenu.classList.contains('hidden')));
langMenu.querySelectorAll('[data-lang]').forEach(button => button.addEventListener('click', () => {
  state.lang = button.dataset.lang;
  try { localStorage.setItem('ob_landing_lang', state.lang); } catch {}
  if (query.searchParams.has('lang')) {
    const url = new URL(location.href);
    url.searchParams.set('lang', state.lang);
    history.replaceState(null, '', url);
  }
  setMenu(false);
  render();
  languageButton.focus();
}));
document.addEventListener('click', event => {
  if (!langMenu.contains(event.target) && !languageButton.contains(event.target)) setMenu(false);
});
document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && !langMenu.classList.contains('hidden')) {
    setMenu(false);
    languageButton.focus();
  }
});
observeSession(signedIn => {
  document.documentElement.dataset.session = signedIn ? 'member' : 'guest';
  document.querySelectorAll('[data-member]').forEach(el => el.hidden = !signedIn);
  document.querySelectorAll('[data-guest]').forEach(el => el.hidden = signedIn);
});
