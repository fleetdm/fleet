// Run with use_figma against YOUR file. Rebuilds a screen captured by capture.js.
//
// D: paste the JSON that capture.js returned.
// READY_PAGE_ID: your file's ✅ Ready page.
// SECTION_NAME: the page path, e.g. "Hosts > Host details".
// parts[0] must be the top nav. The other parts go in a centered 1280px main column.
const D = { parts: [], ck: [], sk: [] };
const READY_PAGE_ID = "0:1";
const SECTION_NAME = "Page > Screen";

// Fallbacks for components that are referenced by other files but not published on
// their own. Key -> [component set key, variant name]. Extend from reference/library.md.
const KM = {
  c1b3e99d0e0773178c258cad9afecc3c7e5c7dea: ["c08917512fb97cb88745590aff5c1d9e15d8bd8f", "State=Normal"],
  "6e47509637939efe2e11ea2ff274451190a934f8": ["c08917512fb97cb88745590aff5c1d9e15d8bd8f", "State=Active"],
  d7c2ab1761061a3016dc565cf35aee5651dd49b0: ["1ba3db1165a460dc262111308ec04747db8f85b0", "Property 1=Active"],
  "551df907f1ca3b23bdf5db9f9ad51feb83821b39": ["1ba3db1165a460dc262111308ec04747db8f85b0", "Property 1=Default"],
  dedcc426233327e4cfb4aa3e0f0db2edd38dfd3d: ["792494d986ea000cd67ef378b64ad92f5cfb05e8", "Type=Secondary, State=Default, Size=Small, Option=Icon before, Emphasis=Default"],
};

const page = await figma.getNodeByIdAsync(READY_PAGE_ID);
await figma.setCurrentPageAsync(page);
const cache = {}, setc = {}, scache = {}, missing = [];
const parseV = (s) => Object.fromEntries((s || "").split(", ").map((x) => x.split("=")));
const comp = async (k) => {
  if (k in cache) return cache[k];
  try {
    cache[k] = await figma.importComponentByKeyAsync(k);
  } catch (e) {
    cache[k] = null;
    const m = KM[k];
    if (m) {
      try {
        const set = (setc[m[0]] ??= await figma.importComponentSetByKeyAsync(m[0]));
        const want = parseV(m[1]);
        let best = null, bs = -1;
        for (const c of set.children) {
          const have = parseV(c.name);
          const sc = Object.entries(want).filter(([a, b]) => have[a] === b).length;
          if (sc > bs) { bs = sc; best = c; }
        }
        cache[k] = best;
      } catch (e2) {}
    }
  }
  return cache[k];
};
const style = async (i) => {
  const k = D.sk[i];
  if (!scache[k]) {
    const s = await figma.importStyleByKeyAsync(k);
    await figma.loadFontAsync(s.fontName);
    scache[k] = s;
  }
  return scache[k];
};
const paint = (h) => {
  const [c, o] = h.split("/");
  return { type: "SOLID", color: { r: parseInt(c.slice(0, 2), 16) / 255, g: parseInt(c.slice(2, 4), 16) / 255, b: parseInt(c.slice(4, 6), 16) / 255 }, opacity: o ? +o : 1 };
};
const loadFonts = async (n) => {
  const ts = n.type === "TEXT" ? [n] : n.findAllWithCriteria({ types: ["TEXT"] });
  for (const t of ts) for (const g of t.getStyledTextSegments(["fontName"])) await figma.loadFontAsync(g.fontName);
};

const build = async (sp, parent) => {
  let n;
  if (sp.t === "T") {
    n = figma.createText();
    // Body small (4efd985c…) when the source text had no library style.
    const st = sp.ts !== undefined ? await style(sp.ts) : await figma.importStyleByKeyAsync("4efd985c11f5d50fbcebfba55a038f73bac4ed63");
    await figma.loadFontAsync(st.fontName);
    n.textStyleId = st.id;
    n.characters = sp.s;
    n.fills = (sp.fi || []).map(paint);
    parent.appendChild(n);
    if (sp.ar === "H") { n.resize(sp.w, n.height); n.textAutoResize = "HEIGHT"; }
  } else if (sp.t === "E" || sp.t === "R") {
    n = sp.t === "E" ? figma.createEllipse() : figma.createRectangle();
    n.resize(sp.w, sp.h);
    n.fills = (sp.fi || []).map(paint);
    if (sp.r) n.cornerRadius = sp.r;
    parent.appendChild(n);
  } else if (sp.t === "I") {
    const c = await comp(D.ck[sp.k]);
    if (!c) { missing.push({ key: D.ck[sp.k], texts: (sp.ov || []).filter(([, v]) => typeof v === "string" && !v.startsWith("#")).map(([, v]) => v) }); return null; }
    n = c.createInstance();
    parent.appendChild(n);
    await loadFonts(n);
    for (const [p, v] of sp.ov || []) {
      let t = n;
      for (const i of p.split(".").map(Number)) t = t && "children" in t ? t.children[i] : null;
      if (!t) continue;
      try {
        if (v === 0) t.visible = false;
        else if (typeof v === "string" && v.startsWith("#")) {
          if (t.type === "INSTANCE") {
            const target = await comp(D.ck[+v.slice(1)]);
            if (target && (await t.getMainComponentAsync()).id !== target.id) { t.swapComponent(target); await loadFonts(t); }
          }
        } else if (t.type === "TEXT") { await loadFonts(t); t.characters = v; }
      } catch (e) {}
    }
  } else {
    n = figma.createFrame();
    n.name = sp.n || "Frame";
    n.fills = (sp.fi || []).map(paint);
    n.resize(Math.max(sp.w, 1), Math.max(sp.h, 1));
    n.clipsContent = false;
    if (sp.lm) {
      n.layoutMode = sp.lm === "H" ? "HORIZONTAL" : "VERTICAL";
      n.itemSpacing = sp.is;
      if (sp.pd) [n.paddingTop, n.paddingRight, n.paddingBottom, n.paddingLeft] = sp.pd;
      if (sp.pa) n.primaryAxisAlignItems = sp.pa;
      if (sp.ca) n.counterAxisAlignItems = sp.ca;
      n.primaryAxisSizingMode = sp.sz[0] === "A" ? "AUTO" : "FIXED";
      n.counterAxisSizingMode = sp.sz[1] === "A" ? "AUTO" : "FIXED";
      if (sp.wr !== undefined) { n.layoutWrap = "WRAP"; n.counterAxisSpacing = sp.wr; }
    }
    if (sp.st) { n.strokes = sp.st.map(paint); n.strokeWeight = sp.sw || 1; }
    if (sp.r) n.cornerRadius = sp.r;
    parent.appendChild(n);
    for (const c of sp.c || []) await build(c, n);
  }
  if (parent.layoutMode && parent.layoutMode !== "NONE") {
    try {
      if (sp.sh) n.layoutSizingHorizontal = sp.sh;
      if (sp.sv) n.layoutSizingVertical = sp.sv;
    } catch (e) {}
  }
  return n;
};

// Section below existing content, gray like Fleet designers' files.
const bottom = Math.max(0, ...page.children.map((c) => c.y + c.height));
const sec = figma.createSection();
sec.name = SECTION_NAME;
sec.fills = [{ type: "SOLID", color: { r: 0.886, g: 0.894, b: 0.918 } }];
page.appendChild(sec);
sec.x = 0;
sec.y = page.children.length > 1 ? bottom + 200 : 0;

const screen = figma.createAutoLayout("VERTICAL", { name: SECTION_NAME });
sec.appendChild(screen);
screen.resize(1600, 100);
screen.counterAxisSizingMode = "FIXED";
screen.fills = [{ type: "SOLID", color: { r: 1, g: 1, b: 1 } }];
screen.clipsContent = true;
await build(D.parts[0], screen);
const main = figma.createAutoLayout("VERTICAL", { name: "Main content", itemSpacing: 24, paddingTop: 32, paddingBottom: 32, paddingLeft: 160, paddingRight: 160 });
main.fills = [];
screen.appendChild(main);
main.layoutSizingHorizontal = "FILL";
for (const p of D.parts.slice(1)) {
  const n = await build(p, main);
  if (n && n.type === "FRAME") n.layoutSizingHorizontal = "FILL";
}
screen.x = 66;
screen.y = 66;
sec.resizeWithoutConstraints(screen.width + 132 + 400, screen.height + 132);

return { section: sec.id, screen: screen.id, height: screen.height, missing };
