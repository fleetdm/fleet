let DATA = window.__DATA__;

// Build DOM without innerHTML: data values are untrusted text.
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k === "text") el.textContent = v;
    else if (k === "style") el.style.cssText = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid == null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
function svg(tag, attrs, ...kids) {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(attrs || {})) if (v != null) el.setAttribute(k, v);
  for (const kid of kids.flat(Infinity)) if (kid != null) el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  return el;
}
function mount(id, ...kids) {
  const el = document.getElementById(id);
  el.replaceChildren(...kids.flat().filter(Boolean));
  return el;
}

// A data file is gzip-compressed JSON, base64-encoded so the artifact serves it as text.
async function dexDecode(text) {
  const bytes = Uint8Array.fromBase64 ? Uint8Array.fromBase64(text) : Uint8Array.from(atob(text), (c) => c.charCodeAt(0));
  const json = new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"));
  return JSON.parse(await new Response(json).text());
}
async function dexFetch(path) {
  const r = await fetch(path);
  if (!r.ok) throw new Error(`${path} returned ${r.status}`);
  return dexDecode((await r.text()).trim());
}

// Each page's script gets a signal that aborts when the viewer moves to another page.
// Pages share one document (see goTo), so anything that outlives a page has to stop on it.
let PAGE_GONE = new AbortController();
function onLeave(leave, undo) {
  if (typeof undo !== "function") return;
  if (leave.aborted) undo();
  else leave.addEventListener("abort", undo, { once: true });
}

// A dashboard's data lives in files under data/, which build.py lists in __parts__; a
// large overview keeps its data in the page, compressed, as __gz__. build.py wraps every
// page script in dexReady() so it draws after they load.
const dexParts = (data, base) => Promise.all([
  ...(data.__gz__ ? [dexDecode(data.__gz__).then((value) => ({ merge: "head", value }))] : []),
  ...(data.__parts__ || []).map((p) => dexFetch(new URL(p, base).href)),
]);
let dexLoaded = null; // the next page's parts, when goTo already has them
let dexDrawn = null; // settles once the page's script has drawn
function dexReady(draw) {
  const data = DATA, leave = PAGE_GONE.signal, wrap = document.querySelector(".wrap");
  const note = h("p", { class: "hint", role: "status" }, "Loading data…");
  if (!dexLoaded) wrap.prepend(note);
  const parts = dexLoaded ? Promise.resolve(dexLoaded) : dexParts(data, document.baseURI);
  dexLoaded = null;
  dexDrawn = parts.then((loaded) => {
    if (leave.aborted) return;
    for (const { key, merge, value } of loaded) {
      if (merge === "head") Object.assign(data, value);
      else if (merge === "list") data[key] = (data[key] || []).concat(value);
      else if (merge === "dict") data[key] = Object.assign(data[key] || {}, value);
      else data[key] = value;
    }
    delete data.__parts__;
    delete data.__gz__;
    note.remove();
    draw(leave);
  }).catch((e) => {
    if (leave.aborted) return;
    note.remove();
    wrap.prepend(empty("This dashboard's data didn't load", `${e.message}. Reload the page; if it keeps happening, check that the last run published every file under data/.`));
  });
}

// Scores show as whole numbers, so cutoffs use that number too: a score shown as 90 gets
// the grade for 90. build.py's meets() counts the overview's good scores the same way.
const meets = (score, cutoff) => Math.round(score) >= cutoff;

const fmt = {
  n: (x) => (x == null || Number.isNaN(x) ? "---" : Number(x).toLocaleString("en-US")),
  pct: (x) => (x == null || Number.isNaN(x) ? "---" : `${Math.round(x)}%`),
  days: (d) => {
    if (d == null || Number.isNaN(d)) return "---";
    if (d < 1) return "same day";
    return `${d < 10 ? (Math.round(d * 10) / 10).toString() : Math.round(d)} ${Math.round(d) === 1 ? "day" : "days"}`;
  },
  date: (iso) => {
    if (!iso) return "---";
    const d = new Date(iso.length === 10 ? iso + "T00:00:00Z" : iso);
    return d.toLocaleDateString("en-US", { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });
  },
  ago: (days) => {
    if (days == null) return "never";
    if (days < 1 / 24) return "just now";
    if (days < 1) return `${Math.round(days * 24)}h ago`;
    if (days < 60) return `${Math.round(days)}d ago`;
    return `${Math.round(days / 30.4)}mo ago`;
  },
  plural: (n, one, many) => `${fmt.n(n)} ${n === 1 ? one : many || one + "s"}`,
};
const pct = (n, d) => (d ? (100 * n) / d : null);
function quantile(xs, q) {
  const s = xs.filter((x) => Number.isFinite(x)).sort((a, b) => a - b);
  if (!s.length) return null;
  const i = (s.length - 1) * q, lo = Math.floor(i), hi = Math.min(lo + 1, s.length - 1);
  return s[lo] + (s[hi] - s[lo]) * (i - lo);
}
const mean = (xs) => (xs.length ? xs.reduce((a, b) => a + b, 0) / xs.length : null);

function vkey(v) {
  return (String(v || "").match(/\d+|[A-Za-z]+/g) || []).map((p) => (/^\d+$/.test(p) ? [0, +p, ""] : [1, 0, p.toLowerCase()]));
}
function vcmp(a, b) {
  const ka = vkey(a), kb = vkey(b);
  for (let i = 0; i < Math.max(ka.length, kb.length); i++) {
    if (!ka[i]) return -1;
    if (!kb[i]) return 1;
    for (let j = 0; j < 3; j++) if (ka[i][j] !== kb[i][j]) return ka[i][j] < kb[i][j] ? -1 : 1;
  }
  return 0;
}

const hostUrl = (id) => `${DATA.fleet_url}/hosts/${id}`;
function hostLink(id, name) {
  return h("a", { href: hostUrl(id), target: "_blank", rel: "noopener", class: "cell-main", onclick: (e) => e.stopPropagation() }, name);
}

// Links between dashboards are relative. A full claude.ai URL opens with _top, because
// claude.ai refuses to load inside an artifact's frame.
function pageLink(href, attrs, ...kids) {
  return h("a", { href, ...(/^https?:/i.test(href || "") ? { target: "_top" } : {}), ...attrs }, ...kids);
}
// [page, tab label, page title when the label is shorter]. Short labels keep all ten tabs on one row from about 900px.
// Overview and Experience score first, the rest by label, and Analytics last, like the overview's cards.
const NAV = [["overview", "Overview"], ["experience", "Experience", "Experience score"], ["ai", "AI", "AI governance"],
  ["connectivity", "Connectivity"], ["lifecycle", "Hardware", "Hardware lifecycle"], ["patch", "Patching", "Patch velocity"],
  ["policies", "Policies"], ["software", "Software", "Software usage"], ["sustainability", "Sustainability"], ["analytics", "Analytics"]];
// The organization's logo from Fleet, light and dark, as Fleet's top nav shows it; Fleet's mark
// when a mode has none. CSS shows the one for the current theme.
const FLEET_MARK = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAADAAAAAwCAYAAABXAvmHAAAACXBIWXMAABYlAAAWJQFJUiTwAAAAAXNSR0IArs4c6QAAAARnQU1BAACxjwv8YQUAAAPXSURBVHgB7ZnPaxtHFMe/b1ZaO8EFCfIHrKHHQqpblUC9+x+0l9AfFDY55VK8pVDannJqS6F09xJ8ihdCfpB/QutAkG/2IceA9w8ISKfEUbwzebOy5Riy4zEMsRz0AWNJ7/m77zHjN/oyhEPinbAj9rFOQIjpD0DYVRWye9eLHJZ8s7nXWVnBOt7XUdiVqLKHNz7PbXV2kqTjH1zmeig80lFQu0oi++LuX/lRHtXFD8NAAAN+E3xITAGlBKK8X5Smh373aC/wPNahBh2FsqoQPf5+tYSx+N+DpUoMoCjAh4XKN5WMehv/lEK/NxWv0TGdo1cJBkzF1zoc0zkxr5JJx1j8VChY8sRAr5K49SyMTcXP/kY38QpJU/yHJy9iU/HHz0ZwcFk26jz/+c/YWPyxUMBbLBHk1fvVChJYa4qxkLUOhGjWUWRfD2hN8Ab/EvaEhti56AhccHQDhXU2j0NDtIA9znQEj8gt22xFyBqD0l6HVLMOz3prHSlVJuQyUn5dWuSX9/rNB1rLR8oTpsQp6Jz7N1bzpvik5aew0OFOS32gibxXjNt8SMHcRHmY00j+7eqYZ3xkakLHdI5Jp5feGZPXjoxNcPFUtWsdev/zW8Mw5l8Jf3i1zlPYEoRihVcp5UZhyU9P9mLeCglXfHX6QN4WREWrhVQ3aqujzwRSNKuHhbYURDFptVLdKBYsWLDg3JmN0Z07o87kM6zz6Ax5Xof1h9pJySrr/3YlhyVqM+lM/P31qQbNdCqo7NKPGzkcUzcw/HsUCB8DNPuCUk4Q9f/oliax15u3A2+JGnVqZ/dGRZdubpRwxNSRmYvX1A3u/D8yOzJD8ZraFHGOXiU4Qgz/fRnDwpHpnP2DZic1eXA7hqWz4y2WwBHCE/ZOyvOanRTbNXsnRbQGR7CDs3dA+h/cEHXlyM7ExXdkPO4K62z6KI7sTIiqkvYOyOSklL2TqpTK4Aix3BJ2Dohz+r9286awP1m2cnb6LHB5oIneL92xJJgdEMfqHAN0Mx1XpIzOrj7IpjnOOOHIhv+NYqGdFGjmgPh14QukulFYMj0TiB3ZkZPCllKsM/FT3SgWLFiw4JNhNkbD0aCzD5/vpFRIx1+2dmUls+0rX+eYU+oGvhoN+AqpbXRSCm+j7W5UYs44vCNrn+qkiHP0KmHOENdePo1h66Rky5mTcoWAZ++klHDnpFyht5C1kyKHTsoVF9+RqXNyUq4QJM9wJwVy5qRcIXxxwE6KytMSFedsd6/nmDNE0Y3GEiIyNaGLV3XO/HHCkV0bPeM7KZmoE3dbKHyspEW3N5dO6h0s4Wvf9LgeAAAAAABJRU5ErkJggg==";
// Full addresses, because the nav outlives the page whose relative links it was drawn from.
const navLink = (p, attrs, ...kids) => (PAGE_URLS[p] ? h("a", { href: PAGE_URLS[p].href, ...attrs }, ...kids) : pageLink(DATA.links[p], attrs, ...kids));
function brand() {
  const logo = DATA.logo || {};
  const kids = ["light", "dark"].map((m) => h("img", { class: `brand-logo ${m}${logo[m] ? "" : " fleet"}`, src: logo[m] || FLEET_MARK, alt: "" }));
  const home = (DATA.links || {}).overview;
  return home ? navLink("overview", { class: "brand", "aria-label": "Overview" }, ...kids) : h("span", { class: "brand" }, ...kids);
}
function dashNav() {
  const links = DATA.links || {};
  const items = NAV.filter(([p]) => p === DATA.page || links[p]);
  if (items.length < 2) return null;
  // data-text reserves the bold width, so the current tab doesn't shift its neighbors.
  const nav = h("nav", { class: "dash-nav", "aria-label": "Dashboards" }, items.map(([p, label, title]) => {
    return navLink(p, { "data-text": label, "data-page": p, title, "aria-current": p === DATA.page ? "page" : null }, label);
  }));
  // A row that doesn't fit slides sideways; the arrows are for mice, so keyboard and screen readers skip them.
  const arrow = (dir) => h("button", {
    type: "button", class: `nav-arrow ${dir}`, tabindex: "-1", "aria-hidden": "true",
    onclick: () => nav.scrollBy({ left: (dir === "l" ? -0.7 : 0.7) * nav.clientWidth, behavior: "smooth" }),
  }, h("span", {}, svg("svg", { viewBox: "0 0 16 16" }, svg("path", { d: dir === "l" ? "M10 3 5 8l5 5" : "M6 3l5 5-5 5" }))));
  const wrap = h("div", { class: "dash-nav-wrap" }, nav, arrow("l"), arrow("r"));
  const edges = () => {
    wrap.classList.toggle("more-l", nav.scrollLeft > 2);
    wrap.classList.toggle("more-r", nav.scrollLeft + nav.clientWidth < nav.scrollWidth - 2);
  };
  nav.addEventListener("scroll", edges, { passive: true });
  const center = () => {
    const cur = nav.querySelector("[aria-current]");
    if (cur && nav.scrollWidth > nav.clientWidth) nav.scrollLeft = cur.offsetLeft - (nav.clientWidth - cur.offsetWidth) / 2;
    edges();
  };
  nav.addEventListener("dex-tab", center);
  new ResizeObserver(center).observe(nav);
  return wrap;
}

// Fleet and platform filters, remembered per viewer.
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* storage unavailable */ } },
};
const PLATFORMS = [["macos", "macOS"], ["windows", "Windows"], ["linux", "Linux"]];
const platformLabel = (p) => (PLATFORMS.find(([k]) => k === p) || [p, p])[1];
let FLEET = "";
// A select-only combobox in the style of Fleet's DropdownWrapper. A native <select> opens the
// OS menu (on macOS, a pop-up over the control), not a list below it.
let ddCount = 0;
// options: [[value, text, disabledReason|null, count|null]]. variant "fleet" is Fleet's heading-size fleet picker.
function dropdown(label, options, value, onChange, variant) {
  const id = `dd-${++ddCount}`;
  let active = Math.max(0, options.findIndex(([v]) => v === value));
  const text = h("span", { class: "dd-value" }, options[active][1]);
  const chevron = svg("svg", { viewBox: "0 0 16 16", "aria-hidden": "true" },
    svg("path", { d: "M12 6l-4 4-4-4", fill: "none", "stroke-width": "2", "stroke-linecap": "round", "stroke-linejoin": "round" }));
  const control = h("button", { type: "button", class: "dd-control", role: "combobox", "aria-label": label,
    "aria-haspopup": "listbox", "aria-expanded": "false", "aria-controls": `${id}-list` }, text, chevron);
  const items = options.map(([v, t, off, n], i) => h("li", { id: `${id}-${i}`, role: "option", class: "dd-option",
    "aria-selected": v === value ? "true" : "false", "aria-disabled": off ? "true" : null, title: off || null,
    onmousemove: () => setActive(i), onmousedown: (e) => e.preventDefault(), onclick: () => choose(i) },
    h("span", {}, t), n == null ? null : h("b", { class: "num" }, fmt.n(n))));
  const menu = h("ul", { id: `${id}-list`, role: "listbox", class: "dd-menu", "aria-label": label, hidden: true }, items);
  // Like a native select, size the control to the longest option so it doesn't jump on change.
  if (!variant) control.style.minWidth = `min(220px, calc(${Math.max(...options.map(([, t]) => [...t].length))}ch + 40px))`;
  const wrap = h("div", { class: variant ? `dd dd-${variant}` : "dd" }, control, menu);
  const isOpen = () => !menu.hidden;
  function setActive(i) {
    active = Math.min(options.length - 1, Math.max(0, i));
    items.forEach((el, j) => el.classList.toggle("active", j === active));
    control.setAttribute("aria-activedescendant", items[active].id);
    const el = items[active];
    if (el.offsetTop < menu.scrollTop) menu.scrollTop = el.offsetTop - 4;
    else if (el.offsetTop + el.offsetHeight > menu.scrollTop + menu.clientHeight) menu.scrollTop = el.offsetTop + el.offsetHeight - menu.clientHeight + 4;
  }
  function open() {
    if (isOpen()) return;
    menu.hidden = false;
    control.setAttribute("aria-expanded", "true");
    setActive(options.findIndex(([v]) => v === value));
    document.addEventListener("mousedown", outside, true);
  }
  function close() {
    if (!isOpen()) return;
    menu.hidden = true;
    control.setAttribute("aria-expanded", "false");
    control.removeAttribute("aria-activedescendant");
    document.removeEventListener("mousedown", outside, true);
  }
  function outside(e) { if (!wrap.contains(e.target)) close(); }
  function choose(i) {
    if (options[i][2]) return;
    close();
    control.focus();
    if (options[i][0] === value) return;
    value = options[i][0];
    text.textContent = options[i][1];
    items.forEach((el, j) => el.setAttribute("aria-selected", j === i ? "true" : "false"));
    onChange(value);
  }
  let typed = "", typedAt = 0;
  control.addEventListener("click", () => (isOpen() ? close() : open()));
  control.addEventListener("blur", () => setTimeout(() => { if (!wrap.contains(document.activeElement)) close(); }));
  control.addEventListener("keydown", (e) => {
    const k = e.key;
    if (!isOpen()) {
      if (["ArrowDown", "ArrowUp", "Enter", " "].includes(k)) { e.preventDefault(); open(); }
      return;
    }
    if (k === "ArrowDown") setActive(active + 1);
    else if (k === "ArrowUp") setActive(active - 1);
    else if (k === "Home") setActive(0);
    else if (k === "End") setActive(options.length - 1);
    else if (k === "PageDown") setActive(active + 8);
    else if (k === "PageUp") setActive(active - 8);
    else if (k === "Enter" || k === " ") choose(active);
    else if (k === "Escape") close();
    else if (k === "Tab") { close(); return; }
    else if (k.length === 1 && !e.metaKey && !e.ctrlKey && !e.altKey) {
      typed = (Date.now() - typedAt < 700 ? typed : "") + k.toLowerCase();
      typedAt = Date.now();
      const hit = options.findIndex(([, t]) => t.toLowerCase().startsWith(typed));
      if (hit >= 0) setActive(hit);
    } else return;
    e.preventDefault();
  });
  return wrap;
}

let PLATFORM = "";
// counts: {macos: n, ...}. unsupported: {linux: "why"} greys a platform out.
// Laid out like Fleet: the fleet picker on the left, the platform filter on the right before the theme.
function renderTop(fleets, onChange, counts = {}, unsupported = {}) {
  const saved = store.get("dex-fleet");
  FLEET = fleets.includes(saved) ? saved : "";
  const savedP = store.get("dex-platform") || "";
  PLATFORM = savedP && counts[savedP] && !unsupported[savedP] ? savedP : "";
  const total = Object.entries(counts).filter(([pk]) => !unsupported[pk]).reduce((a, [, c]) => a + c, 0);
  const fleetPick = dropdown("Fleet", [["", "All fleets"], ...fleets.map((f) => [f, f])], FLEET, (v) => {
    FLEET = v; store.set("dex-fleet", v); onChange();
  }, "fleet");
  const platformPick = dropdown("Platform", [["", "All platforms", null, total], ...PLATFORMS.map(([k, label]) => {
    const n = counts[k] || 0;
    return [k, label, unsupported[k] || (n ? null : `No ${label} hosts`), unsupported[k] ? null : n];
  })], PLATFORM, (v) => { PLATFORM = v; store.set("dex-platform", v); onChange(); });
  const host = DATA.fleet_url.replace(/^https?:\/\//, "");
  const wrap = document.getElementById("top").closest(".wrap");
  mount("top", h("div", { class: "top-row" }, fleetPick, h("div", { class: "controls" }, platformPick, themeToggle())));
  // Freshness and the Fleet link close the page, centered under everything else.
  document.querySelector(".page-meta")?.remove();
  wrap.append(h("p", { class: "page-meta" },
    `Updated ${fmt.date(DATA.generated_at)}, ${DATA.generated_at.slice(11, 16)} UTC · `, h("a", { href: DATA.fleet_url, target: "_blank", rel: "noopener" }, host)));
}
const inPlatform = (p) => !PLATFORM || p === PLATFORM;

// Every page shares one artifact database, which holds at most 25,000 documents. A change
// log adds one per saved change, so keep only its newest entries. logNote() says so on the page.
const LOG_KEEP = 500;
const LOG_SHOWN = 30;
const logNote = () => h("p", { class: "cell-sub" }, `Shows the newest ${LOG_SHOWN} changes. The change log keeps the newest ${fmt.n(LOG_KEEP)}.`);
async function addLogEntry(db, name, entry) {
  // Its own ID, so trimming by "at" never deletes the entry just saved, even when
  // other editors' clocks ran ahead of this one.
  const id = Date.now().toString(36) + Math.random().toString(36).slice(2, 10);
  await db.doc(`${name}/${id}`).set(entry);
  try {
    const snap = await db.collection(name).orderBy("at", "desc").limit(LOG_KEEP + 50).get();
    for (const d of snap.docs.slice(LOG_KEEP)) if (d.id !== id) await db.doc(`${name}/${d.id}`).delete();
  } catch { /* trimming is best effort; the next save tries again */ }
}

// Light, dark, or the viewer's system setting. "System" leaves the theme to
// the viewer's own setting and prefers-color-scheme. The viewer owns
// data-theme and re-stamps it, so the choice goes on data-dex-theme. The
// viewer can also block or clear browser storage, so the choice is also kept
// in the viewer's private record in the artifact's store (db + user
// capabilities; Viewers can't write it and fall back to browser storage).
const THEMES = [["light", "Light"], ["dark", "Dark"], ["", "System"]];
function applyTheme(t) {
  if (t) document.documentElement.setAttribute("data-dex-theme", t);
  else document.documentElement.removeAttribute("data-dex-theme");
}
async function themeDoc() {
  const cl = window.claude;
  if (!cl || !cl.use) return null;
  const [db, user] = await Promise.all([cl.use("db"), cl.use("user")]);
  const id = db && user ? await user.id() : null;
  return id ? db.doc(`data/users/${id}/prefs`) : null;
}
function themeToggle() {
  let theme = store.get("dex-theme") || "";
  let picked = false;
  if (theme) applyTheme(theme);
  const doc = themeDoc().catch(() => null);
  let saving = Promise.resolve();
  const set = (k) => { theme = k; store.set("dex-theme", k); applyTheme(k); draw(); };
  const el = h("div", { class: "seg-toggle small", role: "group", "aria-label": "Theme" });
  const draw = () => el.replaceChildren(...THEMES.map(([k, label]) => h("button", { type: "button", "aria-pressed": theme === k ? "true" : "false",
    onclick: () => {
      if (k === theme) return;
      picked = true;
      set(k);
      saving = saving.then(() => doc).then((d) => d && d.set({ theme: k })).catch(() => { /* read-only viewer: browser storage only */ });
    } }, label)));
  draw();
  doc.then((d) => d && d.get()).then((s) => {
    const t = s && s.exists ? s.data().theme : null;
    if (!picked && t !== theme && THEMES.some(([k]) => k === t)) set(t);
  }).catch(() => {});
  return el;
}
const inFleet = (f) => !FLEET || f === FLEET;

// Tooltip shared by every chart.
const tipEl = h("div", { class: "tip", role: "tooltip", hidden: true });
document.body.append(tipEl);
function showTip(text, x, y) {
  tipEl.textContent = text;
  tipEl.hidden = false;
  const r = tipEl.getBoundingClientRect();
  tipEl.style.left = `${Math.min(Math.max(8, x + 12), innerWidth - r.width - 8)}px`;
  tipEl.style.top = `${Math.max(8, y - r.height - 12)}px`;
}
const hideTip = () => (tipEl.hidden = true);
function tip(el, text) {
  const show = (x, y) => showTip(typeof text === "function" ? text() : text, x, y);
  el.addEventListener("mousemove", (e) => show(e.clientX, e.clientY));
  el.addEventListener("mouseleave", hideTip);
  el.addEventListener("focus", () => { const r = el.getBoundingClientRect(); show(r.left + r.width / 2, r.top); });
  el.addEventListener("blur", hideTip);
  if (!el.hasAttribute("tabindex")) el.setAttribute("tabindex", "0");
  return el;
}

// Daily trends. DATA.trend is [[date, {"<fleet>|<platform>": {field: n}}], ...],
// so each field can be summed over the fleets and platforms the filters select.
const RANGES = [[30, "30 days"], [90, "90 days"], [366, "1 year"]];
let RANGE = Number(store.get("dex-range")) || 90;
if (!RANGES.some(([d]) => d === RANGE)) RANGE = 90;
function trendRows(fields) {
  const cutoff = new Date(Date.parse(DATA.generated_at) - RANGE * 864e5).toISOString().slice(0, 10);
  return (DATA.trend || []).filter(([date]) => date > cutoff).map(([date, byKey]) => {
    const row = { date };
    for (const f of fields) row[f] = 0;
    for (const [k, counts] of Object.entries(byKey)) {
      const i = k.lastIndexOf("|");
      if (!inFleet(k.slice(0, i)) || !inPlatform(k.slice(i + 1))) continue;
      for (const f of fields) row[f] += counts[f] || 0;
    }
    return row;
  });
}

// Charts draw at their container's width, so they redraw on resize. Detached
// charts from earlier renders are dropped once they've drawn.
const trendCharts = new Set();
const trendRO = new ResizeObserver((entries) => entries.forEach((e) => e.target._draw()));
const shortDate = (t) => new Date(t).toLocaleDateString("en-US", { month: "short", day: "numeric", timeZone: "UTC" });

// One y-axis, so every series shares a unit. series: [{label, color, value(row)}].
// kind "bar" draws the first series as one bar per day.
function trendChart({ rows, series, kind = "line", yFmt = fmt.n, yMax, label }) {
  const el = h("div", { class: "trend" });
  const vals = rows.flatMap((r) => series.map((s) => s.value(r))).filter(Number.isFinite);
  const max = Math.max(0, ...vals);
  const step = yMax ? yMax / 4 : max <= 4 ? 1 : (() => {
    const raw = max / 4, mag = 10 ** Math.floor(Math.log10(raw));
    return [1, 2, 2.5, 5, 10].map((m) => m * mag).find((x) => x >= raw);
  })();
  const top = yMax || Math.max(step, Math.ceil(max / step) * step);
  const day = (d) => Date.parse(d + "T00:00:00Z");
  const t0 = day(rows[0].date), days = Math.max(1, Math.round((day(rows[rows.length - 1].date) - t0) / 864e5));
  const last = rows[rows.length - 1];
  const summary = `${label}. ${fmt.date(last.date)}: ${series.map((s) => `${s.label} ${yFmt(s.value(last))}`).join(", ")}.`;

  el._draw = () => {
    const W = Math.max(260, el.clientWidth), H = 200;
    const direct = kind === "line" && series.length > 1 && W >= 560;
    const L = 40, T = 8, B = 24, R = direct ? 20 + 7 * Math.max(...series.map((s) => s.label.length)) : 12;
    const pw = W - L - R, ph = H - T - B;
    const slot = kind === "bar" ? pw / (days + 1) : 0;
    const x = (d) => L + slot / 2 + ((day(d) - t0) / 864e5) * (kind === "bar" ? slot : pw / days);
    const y = (v) => T + (1 - v / top) * ph;
    const yTicks = [];
    for (let v = 0; v <= top + 1e-9; v += step) yTicks.push(v);
    const every = [1, 2, 7, 14, 30, 61, 91, 183].find((n) => days / n <= Math.max(2, Math.floor(pw / 80))) || 183;
    const xTicks = [];
    for (let i = 0; i <= days; i += every) xTicks.push(t0 + i * 864e5);

    const marks = [];
    if (kind === "bar") {
      const s = series[0], w = Math.max(1, slot - 2);
      for (const r of rows) {
        const v = s.value(r);
        if (!(v > 0)) continue;
        const bx = x(r.date) - w / 2, y0 = y(0), y1 = y(v), rad = Math.min(4, w / 2, y0 - y1);
        marks.push(svg("path", { style: `fill:${s.color}`, d: `M${bx},${y0}V${y1 + rad}Q${bx},${y1} ${bx + rad},${y1}H${bx + w - rad}Q${bx + w},${y1} ${bx + w},${y1 + rad}V${y0}Z` }));
      }
    } else {
      const ends = [];
      for (const s of series) {
        let d = "", pen = "M", end = null;
        for (const r of rows) {
          const v = s.value(r);
          if (!Number.isFinite(v)) { pen = "M"; continue; }
          d += `${pen}${x(r.date).toFixed(1)},${y(v).toFixed(1)}`;
          pen = "L";
          end = [r.date, v];
        }
        if (!end) continue;
        if (series.length === 1) {
          const first = rows.find((r) => Number.isFinite(s.value(r)));
          if (first) marks.push(svg("path", { d: `${d}L${x(end[0]).toFixed(1)},${y(0).toFixed(1)}L${x(first.date).toFixed(1)},${y(0).toFixed(1)}Z`, style: `fill:${s.color};fill-opacity:0.1;stroke:none` }));
        }
        marks.push(svg("path", { class: "halo", d }), svg("path", { class: "series", style: `stroke:${s.color}`, d }));
        marks.push(svg("circle", { class: "marker", cx: x(end[0]), cy: y(end[1]), r: 5, style: `fill:${s.color}` }));
        ends.push({ s, y: y(end[1]) });
      }
      // Direct labels at the line ends, nudged apart so close values don't overlap.
      if (direct) {
        ends.sort((a, b) => a.y - b.y);
        for (let i = 1; i < ends.length; i++) ends[i].y = Math.max(ends[i].y, ends[i - 1].y + 14);
        const over = ends.length ? ends[ends.length - 1].y - (H - B) : 0;
        for (const e of ends) {
          marks.push(svg("text", { x: W - R + 10, y: e.y - Math.max(0, over) + 4 }, e.s.label));
        }
      }
    }

    const cross = svg("line", { class: "cross", y1: T, y2: H - B, visibility: "hidden" });
    const dots = svg("g", { visibility: "hidden" });
    let at = -1;
    const point = (i, clientX, clientY) => {
      at = Math.max(0, Math.min(rows.length - 1, i));
      const r = rows[at], cx = x(r.date);
      cross.setAttribute("x1", cx); cross.setAttribute("x2", cx);
      cross.setAttribute("visibility", "visible"); dots.setAttribute("visibility", "visible");
      dots.replaceChildren(...(kind === "line" ? series.map((s) => {
        const v = s.value(r);
        return Number.isFinite(v) ? svg("circle", { class: "marker", cx, cy: y(v), r: 5, style: `fill:${s.color}` }) : null;
      }) : []));
      const box = g.getBoundingClientRect();
      showTip([fmt.date(r.date), ...series.map((s) => `${s.label}: ${yFmt(s.value(r))}`)].join("\n"),
        clientX ?? box.left + cx, clientY ?? box.top + T);
    };
    const clear = () => { cross.setAttribute("visibility", "hidden"); dots.setAttribute("visibility", "hidden"); hideTip(); };
    const nearest = (px) => rows.reduce((best, r, i) => (Math.abs(x(r.date) - px) < Math.abs(x(rows[best].date) - px) ? i : best), 0);
    const hit = svg("rect", { class: "hit", x: L, y: T, width: pw, height: ph, tabindex: "0", "aria-label": `${summary} Use the arrow keys to read each day.` });
    hit.addEventListener("mousemove", (e) => point(nearest(e.clientX - g.getBoundingClientRect().left), e.clientX, e.clientY));
    hit.addEventListener("mouseleave", clear);
    hit.addEventListener("blur", clear);
    hit.addEventListener("focus", () => point(at < 0 ? rows.length - 1 : at));
    hit.addEventListener("keydown", (e) => {
      const move = { ArrowLeft: -1, ArrowRight: 1, Home: -rows.length, End: rows.length }[e.key];
      if (move) { e.preventDefault(); point(at + move); }
    });

    const g = svg("svg", { width: "100%", height: H, viewBox: `0 0 ${W} ${H}`, role: "img", "aria-label": summary },
      yTicks.map((v) => [svg("line", { class: v ? "grid-line" : "axis", x1: L, x2: W - R, y1: y(v), y2: y(v) }),
        svg("text", { x: L - 8, y: y(v) + 4, "text-anchor": "end" }, yFmt(v))]),
      // A date centered on its tick needs about 62px before the right-aligned label for the last day.
      xTicks.filter((t) => x(last.date) - x(new Date(t).toISOString().slice(0, 10)) > 64)
        .map((t) => svg("text", { x: x(new Date(t).toISOString().slice(0, 10)), y: H - 6, "text-anchor": "middle" }, shortDate(t))),
      svg("text", { x: x(last.date), y: H - 6, "text-anchor": "end" }, last.date === new Date().toISOString().slice(0, 10) ? "Today" : shortDate(last.date)),
      marks, cross, dots, hit);
    el.replaceChildren(...[series.length > 1 ? legend(series.map((s) => [s.label, s.color])) : null, g].filter(Boolean));
    el._drawn = true;
  };
  for (const c of trendCharts) if (c._drawn && !c.isConnected) { trendRO.unobserve(c); trendCharts.delete(c); }
  trendCharts.add(el);
  trendRO.observe(el);
  return el;
}

// Fills #trend with one panel per chart and #trend-tools with the range switch.
// panels: [{title, series, kind, yFmt, yMax, note}]; fields: the trend fields they read.
function renderTrend(fields, panels) {
  const rows = trendRows(fields);
  const range = h("div", { class: "seg-toggle small", role: "group", "aria-label": "Trend range" },
    RANGES.map(([d, label]) => h("button", { type: "button", "aria-pressed": RANGE === d ? "true" : "false",
      onclick: () => { RANGE = d; store.set("dex-range", String(d)); renderTrend(fields, panels); } }, label)));
  mount("trend-tools", rows.length ? copyButton("Copy as CSV", () => csv([["date", ...fields], ...rows.map((r) => [r.date, ...fields.map((f) => r[f])])])) : null, range);
  const since = DATA.trend && DATA.trend.length ? DATA.trend[0][0] : null;
  mount("trend", panels.map((p) => h("div", { class: "panel" }, h("h3", {}, p.title),
    rows.length >= 2 ? trendChart({ ...p, rows, label: p.title })
      : empty("Not enough history yet", `${since ? `Daily history starts ${fmt.date(since)}. ` : ""}A trend appears once two days are recorded in the selected range.`),
    p.note ? h("p", { class: "panel-note" }, p.note) : null)));
}

// One row per item; each row is a track of colored segments. An item with onclick is a
// toggle button, pressed when item.pressed is true.
// ---- Paper components -------------------------------------------------------
// One function per component in the Paper file (DEX-Overhaul), named after it in camelCase
// and taking the same props. Pages compose these; their look lives in base.css as classes,
// so light and dark come from the tokens.

// Paper Stat: label, big value, small note. statStrip() is Paper StatStrip, a row of them.
function stat(k, v, s) {
  return h("div", { class: "stat" }, h("span", { class: "k" }, k), h("span", { class: "v" }, v), h("span", { class: "s" }, s));
}
const statStrip = (...stats) => h("div", { class: "stats" }, stats);
// Paper RailRow: a label and its number. tone "bad" turns the number red. rail() stacks them.
function railRow(label, value, tone) {
  return h("div", { class: "rail-row" }, h("span", {}, label), h("b", { class: tone === "bad" ? "hl-bad" : null }, value));
}
const rail = (...rows) => h("div", { class: "rail" }, rows);
// Paper Tile: a rounded panel with a title.
const tile = (title, ...children) => h("div", { class: "panel" }, title ? h("h3", {}, title) : null, children);
// Paper CategoryCard: a pressable card; the pressed one fills with the accent.
function categoryCard({ name, score, lines, pressed, title, onclick }) {
  return h("button", { type: "button", class: "cat", "aria-pressed": pressed ? "true" : "false", title, onclick },
    h("span", { class: "cat-name" }, name), h("b", { class: "cat-score" }, score), lines.map((l) => h("span", { class: "s" }, l)));
}
// Paper RingGauge: score 0 to 100 on a track, the number, grade and caption in the middle.
// grade is the letter; tone (good, info, warn, bad) colors its chip.
function ringGauge(score, grade, caption, tone) {
  const R = 120, C = 2 * Math.PI * R;
  const ok = Number.isFinite(score);
  return h("div", { class: "ring", role: "img", "aria-label": `${ok ? `Average score ${Math.round(score)} of 100${grade ? `, grade ${grade}` : ""}` : "No score yet"}${caption ? `, ${caption}` : ""}` },
    svg("svg", { viewBox: "0 0 260 260", "aria-hidden": "true" },
      svg("circle", { class: "ring-track", cx: 130, cy: 130, r: R }),
      ok ? svg("circle", { class: "ring-arc", cx: 130, cy: 130, r: R, transform: "rotate(-90 130 130)",
        "stroke-dasharray": `${(C * Math.max(0, Math.min(100, score))) / 100} ${C}` }) : null),
    h("div", { class: "ring-mid", "aria-hidden": "true" }, h("b", {}, ok ? String(Math.round(score)) : "---"),
      grade ? h("span", { class: "ring-grade" }, "Grade", h("span", { class: "grade", style: `--tone:var(--${tone || "neutral"})` }, grade)) : null, caption ? h("span", {}, caption) : null));
}

function barRows(items, max) {
  const top = max || Math.max(1, ...items.map((it) => it.segs.reduce((a, s) => a + s.value, 0)));
  return h("div", { class: "bars" }, items.map((it) => {
    const total = it.segs.reduce((a, s) => a + s.value, 0);
    const segs = it.segs.filter((s) => s.value > 0);
    // Widths leave room for the 2px gaps, so a full bar fills its track exactly.
    const gaps = Math.max(0, segs.length - 1) * 2;
    const track = h("div", { class: "track", role: "img", "aria-label": `${it.label}: ${it.valueText ?? total}` },
      segs.map((s) => tip(h("div", { class: "seg", style: `width:calc((100% - ${gaps}px) * ${s.value / top});background:${s.color}` }), s.tip)));
    const press = it.onclick ? (e) => {
      if (e.type === "keydown" && e.key !== "Enter" && e.key !== " ") return;
      e.preventDefault();
      it.onclick();
    } : null;
    return h("div", { class: it.onclick ? "bar-row click" : "bar-row",
      ...(press ? { role: "button", tabindex: "0", "aria-pressed": it.pressed ? "true" : "false", onclick: press, onkeydown: press } : {}) },
      h("span", { class: "lbl", title: it.label }, it.label), track, h("span", { class: "val" }, it.valueText ?? fmt.n(total)));
  }));
}
function legend(entries) {
  return h("div", { class: "legend" }, entries.map(([label, color]) => h("span", {}, h("i", { style: `background:${color}` }), label)));
}
// Paper Pill. tint: a capsule for a Decision-type value; leave it off for the dot version used in group headers and chips.
function pill(label, tone, tint) {
  return h("span", { class: tint ? `pill tint${tone === "good" || tone === "bad" || tone === "warn" ? ` ${tone}` : ""}` : "pill", style: `--tone:var(--${tone})` }, label);
}
function mini(p, tone) {
  return h("span", { class: "mini", style: `--tone:var(--${tone})`, "aria-hidden": "true" }, h("span", { style: `width:${Math.max(0, Math.min(100, p))}%` }));
}
// Paper EmptyState.
function empty(title, body) {
  return h("div", { class: "empty" }, h("b", {}, title), body);
}

// Sortable table. columns: {key, label, num, value(row), cell(row)}.
// Each group shows its first 200 rows, then a button for more, so a big fleet doesn't
// put thousands of rows on the page at once.
const TABLE_ROWS = 200;
function sortTable({ columns, groups, sort, onRow, detail, id }) {
  let [key, dir] = sort;
  let open = null;
  const shown = groups.map(() => TABLE_ROWS);
  const wrap = h("div", { class: "tbl-wrap" });
  function draw() {
    const col = columns.find((c) => c.key === key);
    const cmp = (a, b) => {
      const va = col.value(a), vb = col.value(b);
      if (va == null && vb == null) return 0;
      if (va == null) return 1;
      if (vb == null) return -1;
      return (va < vb ? -1 : va > vb ? 1 : 0) * (dir === "asc" ? 1 : -1);
    };
    const head = h("tr", {}, columns.map((c) => h("th", { class: c.num ? "r" : null, scope: "col", "aria-sort": c.key === key ? (dir === "asc" ? "ascending" : "descending") : null },
      h("button", { type: "button", onclick: () => { if (key === c.key) dir = dir === "asc" ? "desc" : "asc"; else { key = c.key; dir = c.num ? "desc" : "asc"; } draw(); } }, c.label))));
    const body = h("tbody");
    groups.forEach((g, gi) => {
      if (g.label) body.append(h("tr", { class: "group" }, h("td", { colspan: columns.length }, g.pill || "", " ", g.label, g.hint ? h("span", { class: "hint" }, g.hint) : "")));
      const sorted = [...g.rows].sort(cmp);
      for (const row of sorted.slice(0, shown[gi])) {
        const rid = row._id;
        const tr = h("tr", { class: onRow || detail ? "click" : null }, columns.map((c) => h("td", { class: c.num ? "r" : null }, c.cell ? c.cell(row) : c.value(row) ?? "---")));
        if (detail) {
          tr.setAttribute("tabindex", "0");
          tr.setAttribute("aria-expanded", open === rid ? "true" : "false");
          const toggle = () => { open = open === rid ? null : rid; draw(); };
          tr.addEventListener("click", toggle);
          tr.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); toggle(); } });
        }
        body.append(tr);
        if (detail && open === rid) body.append(h("tr", { class: "detail" }, h("td", { colspan: columns.length }, detail(row))));
      }
      const more = sorted.length - shown[gi];
      if (more > 0) body.append(h("tr", {}, h("td", { colspan: columns.length },
        h("button", { type: "button", class: "btn", onclick: () => { shown[gi] += 1000; draw(); } }, more > 1000 ? `Show 1,000 more of ${fmt.n(more)}` : `Show ${fmt.n(more)} more`))));
    });
    wrap.replaceChildren(h("table", { class: "tbl", id }, h("thead", {}, head), body));
  }
  draw();
  return wrap;
}

// fleetdm.com's primary-button spotlight follows the cursor.
document.addEventListener("pointermove", (e) => {
  const b = e.pointerType === "mouse" && e.target.closest && e.target.closest(".btn.primary");
  if (!b) return;
  const r = b.getBoundingClientRect();
  b.style.setProperty("--spotlight-x", `${e.clientX - r.left}px`);
  b.style.setProperty("--spotlight-y", `${e.clientY - r.top}px`);
}, { passive: true });

// Clipboard copy needs a click; fall back to a selectable box.
function copyButton(label, text) {
  const btn = h("button", { type: "button", class: "btn" }, label);
  btn.addEventListener("click", async () => {
    const t = text();
    try {
      await navigator.clipboard.writeText(t);
      btn.textContent = "Copied";
      setTimeout(() => (btn.textContent = label), 1600);
    } catch {
      const ta = h("textarea", { class: "mono", style: "width:100%;height:140px;margin-top:8px", readonly: true }, t);
      btn.after(ta);
      ta.select();
    }
  });
  return btn;
}
const csv = (rows) => rows.map((r) => r.map((v) => `"${String(v ?? "").replace(/"/g, '""')}"`).join(",")).join("\n");

// ---- moving between pages ----
// Like Fleet, the top nav stays put and only the page under it changes. Each page is still
// its own file, so links, bookmarks, and new tabs work. A click fetches that file and its
// data, then swaps in its styles, content, and script. If anything about that fails, or
// the dashboards were rebuilt with different code, the browser opens the link as usual.
const samePlace = (url) => url.origin + url.pathname.replace(/index\.html$/, "");
const PAGE_URLS = {};
for (const [p, link] of Object.entries(DATA.links || {})) {
  try {
    const url = new URL(link, document.baseURI);
    if (url.origin === location.origin) PAGE_URLS[p] = url;
  } catch { /* no usable base address: plain links */ }
}
function pageAt(href) {
  let at;
  try { at = samePlace(new URL(href, document.baseURI)); } catch { return null; }
  return Object.keys(PAGE_URLS).find((p) => samePlace(PAGE_URLS[p]) === at) || null;
}
// False on a host that serves pages at other addresses than their links; those get full loads.
const CAN_SWAP = pageAt(location.href) === DATA.page;
const onThisPage = () => !CAN_SWAP || pageAt(location.href) === DATA.page;

function markTab(page) {
  const nav = document.querySelector(".dash-nav");
  if (!nav) return;
  for (const a of nav.children) {
    if (a.dataset.page === page) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
  nav.dispatchEvent(new Event("dex-tab"));
}

let trip = null; // the page change in progress
function cancelTrip() {
  if (!trip) return;
  trip.abort();
  trip = null;
  document.querySelector(".wrap").removeAttribute("aria-busy");
  markTab(DATA.page);
}
async function goTo(href, { push = true, y = 0 } = {}) {
  cancelTrip();
  const mine = (trip = new AbortController());
  const url = new URL(href, document.baseURI);
  markTab(pageAt(href));
  document.querySelector(".wrap").setAttribute("aria-busy", "true");
  let next, data, parts;
  try {
    const r = await fetch(url.origin + url.pathname + url.search, { signal: mine.signal });
    if (!r.ok) throw new Error(`${url.pathname} returned ${r.status}`);
    const doc = new DOMParser().parseFromString(await r.text(), "text/html");
    next = { title: doc.title, wrap: doc.querySelector(".wrap") };
    for (const id of ["style", "base", "data", "page"]) next[id] = doc.getElementById(`dex-${id}`).textContent;
    if (next.base !== document.getElementById("dex-base").textContent) throw new Error("rebuilt with different code");
    data = JSON.parse(next.data.slice(next.data.indexOf("=") + 1).replace(/;\s*$/, ""));
    parts = await dexParts(data, url);
  } catch {
    if (mine.signal.aborted) return;
    if (push) location.assign(url.href);
    else location.reload();
    return;
  }
  if (mine.signal.aborted) return;
  trip = null;
  if (push) {
    history.replaceState({ ...history.state, y: scrollY }, "");
    history.pushState(null, "", url.href);
  }
  PAGE_GONE.abort();
  PAGE_GONE = new AbortController();
  hideTip();
  DATA = data;
  dexLoaded = parts;
  dexDrawn = null;
  document.title = next.title;
  document.getElementById("dex-style").textContent = next.style;
  document.querySelector(".wrap").replaceWith(document.importNode(next.wrap, true));
  // A <script> from a parsed document never runs, so run its text in a new one.
  const script = h("script", {}, next.page);
  document.body.append(script);
  script.remove();
  if (!dexDrawn) { location.reload(); return; } // the host doesn't allow added scripts
  await dexDrawn;
  if (PAGE_GONE.signal.aborted || trip) return;
  scrollTo(0, y);
  // A link inside the old page is gone, and keyboard focus with it.
  if (document.activeElement === document.body) document.querySelector(".dash-nav [aria-current]")?.focus({ preventScroll: true });
}

if (CAN_SWAP) {
  document.addEventListener("click", (e) => {
    if (e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const a = e.target.closest && e.target.closest("a[href]");
    if (!a || a.target || a.hasAttribute("download")) return;
    const page = pageAt(a.href);
    if (page && page !== DATA.page) {
      e.preventDefault();
      goTo(a.href);
    } else if (page && a.closest(".site-nav")) {
      // The current tab: back to the page's main view, at the top.
      e.preventDefault();
      cancelTrip();
      if (location.hash.length > 1) location.hash = "";
      scrollTo(0, 0);
    }
  });
  // Back and forward. A change of #fragment within a page is that page's to handle.
  addEventListener("popstate", (e) => {
    if (onThisPage()) cancelTrip();
    else goTo(location.href, { push: false, y: (e.state && e.state.y) || 0 });
  });
}

// The nav spans the window above the page column, like Fleet's.
document.querySelector(".wrap").before(h("div", { class: "site-nav" }, brand(), dashNav()));
