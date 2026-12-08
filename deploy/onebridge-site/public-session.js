function observeSession(notify) {
  const origin = 'https://api.onebridge.site';
  const frame = document.createElement('iframe');
  frame.hidden = true;
  frame.title = 'OneBridge';
  frame.setAttribute('aria-hidden', 'true');
  const check = () => frame.contentWindow?.postMessage('onebridge-session-check', origin);
  window.addEventListener('message', event => {
    if (event.origin === origin && event.source === frame.contentWindow &&
        event.data?.type === 'onebridge-session' && typeof event.data.authenticated === 'boolean') {
      notify(event.data.authenticated);
    }
  });
  frame.onload = check;
  frame.src = origin + '/session-status.html';
  document.body.append(frame);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) check(); });
  window.addEventListener('pageshow', check);
}
