(() => {
  const data = JSON.parse(document.getElementById("page-data").textContent);
  const $ = (selector) => document.querySelector(selector);
  const all = (selector) => [...document.querySelectorAll(selector)];
  const pref = "onebridge.site.lang";
  let lang = document.documentElement.lang === "en" ? "en" : "zh";
  let mode = "simple";
  let connected = false;
  let connection = "hosted";
  let model = 0;
  const rates = [21.6, 108, 18];
  const text = (key) => data.words[key][lang === "en" ? 1 : 0];
  const urlFor = (path, choice) => path + (choice === "en" ? "?lang=en" : "");
  function preview() {
    if (!$("#desktop")) return;
    all("[data-mode]").forEach((b) =>
      b.setAttribute("aria-pressed", String(b.dataset.mode === mode)),
    );
    all("[data-panel]").forEach((p) => {
      p.hidden = p.dataset.panel !== mode;
    });
    all("[data-connected]").forEach((e) => {
      e.textContent = text(connected ? "connected" : "ready");
    });
    $("#connect").textContent = text(connected ? "resetPreview" : "connect");
    all("[data-profile]").forEach((b) => {
      const active = b.dataset.profile === connection;
      b.setAttribute("aria-pressed", String(active));
      b.textContent = text(active ? "selected" : "choose");
    });
  }
  function calculate() {
    if (!$("#volume")) return;
    const volume = Number($("#volume").value),
      hits = Number($("#ratio").value);
    const normal = rates[model],
      read = normal / 10;
    const base = normal * volume,
      withCache = (volume * ((100 - hits) * normal + hits * read)) / 100;
    const money = (v) =>
      "¥" +
      v.toLocaleString(lang === "en" ? "en-US" : "zh-CN", {
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      });
    const values = {
      volume,
      ratio: hits + "%",
      unitRate: money(normal),
      readRate: money(read),
      base: money(base),
      cached: money(withCache),
      saved: money(base - withCache),
    };
    all("[data-out]").forEach((n) => {
      n.textContent = values[n.dataset.out];
    });
    all("[data-model]").forEach((b, i) =>
      b.setAttribute("aria-pressed", String(i === model)),
    );
  }
  function localize(choice, changeURL) {
    lang = choice;
    const en = lang === "en";
    document.documentElement.lang = en ? "en" : "zh-CN";
    all("[data-t]").forEach((n) => {
      n.textContent = text(n.dataset.t);
    });
    all("[data-label]").forEach((n) =>
      n.setAttribute("aria-label", text(n.dataset.label)),
    );
    all("[data-local]").forEach((n) => {
      n.href = urlFor(n.dataset.local, choice);
    });
    all("[data-lang]").forEach((n) =>
      n.setAttribute("aria-current", String(choice === n.dataset.lang)),
    );
    const canonical = data.origin + urlFor(data.path, choice);
    $("link[rel=canonical]").href = canonical;
    document.title = text(data.title);
    for (const [selector, value] of [
      ["meta[name=description]", text(data.description)],
      ['meta[property="og:title"]', document.title],
      ['meta[property="og:description"]', text(data.description)],
      ['meta[property="og:url"]', canonical],
      ['meta[property="og:locale"]', en ? "en_US" : "zh_CN"],
      ['meta[property="og:locale:alternate"]', en ? "zh_CN" : "en_US"],
    ])
      $(selector).content = value;
    if (changeURL) {
      const url = new URL(location.href);
      url.searchParams.set("lang", choice);
      history.replaceState(null, "", url);
    }
    preview();
    calculate();
  }
  const explicit = new URL(location.href).searchParams.get("lang");
  let saved;
  try {
    saved = localStorage.getItem(pref);
    if (["zh", "en"].includes(explicit)) localStorage.setItem(pref, explicit);
  } catch {}
  if (!explicit && (saved === "en" || saved === "zh") && saved !== lang)
    localize(saved, true);
  else {
    preview();
    calculate();
  }
  const nav = $(".site-head");
  const onScroll = () => nav.classList.toggle("scrolled", scrollY > 12);
  onScroll();
  addEventListener("scroll", onScroll, { passive: true });
  document.addEventListener("click", (event) => {
    const b = event.target.closest("a,button,dialog");
    if (!b) return;
    if (b.dataset.lang) {
      event.preventDefault();
      try {
        localStorage.setItem(pref, b.dataset.lang);
      } catch {}
      localize(b.dataset.lang, true);
      return;
    }
    if (b.dataset.modal) {
      const d = document.getElementById("dialog-" + b.dataset.modal);
      if (d && d.showModal) {
        event.preventDefault();
        d.showModal();
      }
      return;
    }
    if (b.hasAttribute("data-close")) {
      b.closest("dialog").close();
      return;
    }
    if (b.tagName === "DIALOG" && event.target === b) {
      const r = b.getBoundingClientRect();
      if (
        event.clientX < r.left ||
        event.clientX > r.right ||
        event.clientY < r.top ||
        event.clientY > r.bottom
      )
        b.close();
      return;
    }
    if (b.dataset.mode || b.hasAttribute("data-preview-pro")) {
      mode = b.dataset.mode || "pro";
      preview();
      return;
    }
    if (b.id === "connect") {
      connected = !connected;
      preview();
      return;
    }
    if (b.dataset.profile) {
      connection = b.dataset.profile;
      preview();
      return;
    }
    if (b.hasAttribute("data-model")) {
      model = Number(b.dataset.model);
      calculate();
    }
  });
  for (const id of ["#volume", "#ratio"])
    $(id)?.addEventListener("input", calculate);
  if (
    "IntersectionObserver" in window &&
    !matchMedia("(prefers-reduced-motion: reduce)").matches
  ) {
    const io = new IntersectionObserver(
      (entries) => {
        entries
          .filter((e) => e.isIntersecting)
          .forEach((e) => {
            e.target.classList.add("revealing");
            io.unobserve(e.target);
          });
      },
      { threshold: 0.04 },
    );
    all("[data-reveal]")
      .filter((n) => n.getBoundingClientRect().top >= innerHeight)
      .forEach((n) => io.observe(n));
  }
})();
