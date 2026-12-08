const packagePaths = {mac:'/installers/OneBridge-macOS-universal.dmg', win:'/installers/OneBridge-windows-x64.exe'};
const readyPackages = new Set();

function renderInstaller() {
  const path = packagePaths[state.os];
  const ready = readyPackages.has(path);
  const link = document.getElementById('active-installer');
  if (ready) link.href = path;
  else link.removeAttribute('href');
  link.hidden = !ready;
  document.getElementById('btn-to-guide').hidden = ready;
  const consoleLink = document.getElementById('btn-to-console');
  consoleLink.classList.toggle('btn-primary', !ready);
  consoleLink.classList.toggle('btn-outline', ready);
  document.getElementById('dl-file-meta').textContent = ready ? path.split('/').pop() : I18N[state.lang]['app.pending'];
}

async function checkInstallers() {
  const options = {cache:'no-store', credentials:'omit', redirect:'error'};
  try {
    const manifest = await fetch('/installers/manifest.json', options);
    if (!manifest.ok) return;
    const published = await manifest.json();
    await Promise.allSettled(Object.values(packagePaths).map(async path => {
      const release = published?.[path];
      if (!release || !/^[a-f0-9]{64}$/.test(release.sha256) || !Number.isSafeInteger(release.bytes) || release.bytes <= 0) return;
      const file = await fetch(path, {...options, method:'HEAD'});
      if (!file.ok || file.headers.get('Content-Disposition') !== 'attachment' || Number(file.headers.get('Content-Length')) !== release.bytes) return;
      readyPackages.add(path);
      renderInstaller();
    }));
  } catch { /* Keep the web console and guide available when publication cannot be verified. */ }
}
void checkInstallers();
