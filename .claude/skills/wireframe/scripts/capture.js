// Run with use_figma against the SOURCE file (another issue's wireframe). Read-only.
// Returns a compact JSON spec to paste into rebuild.js.
//
// PAGE_ID: the source page that holds the screen (usually the ✅ Ready page).
// NODE_IDS: the nodes to capture, in top-to-bottom order. Capture the screen's top nav
//   and the children of its main content column, not the whole screen frame. Skip
//   sections you don't need, like long tables below the fold.
// LIMIT: node id -> max children to keep, for long lists (activity items, table rows).
const PAGE_ID = "0:1";
const NODE_IDS = ["0:2"];
const LIMIT = {};

await figma.setCurrentPageAsync(await figma.getNodeByIdAsync(PAGE_ID));
const hex = (c) => [c.r, c.g, c.b].map((v) => Math.round(v * 255).toString(16).padStart(2, "0")).join("");
const paints = (arr) => {
  if (!Array.isArray(arr)) return undefined;
  const r = arr
    .filter((p) => p.visible !== false && p.type === "SOLID")
    .map((p) => (p.opacity !== undefined && p.opacity < 1 ? `${hex(p.color)}/${+p.opacity.toFixed(2)}` : hex(p.color)));
  return r.length ? r : undefined;
};
const sk = {};
const styleKey = async (id) => {
  if (!id || typeof id !== "string") return undefined;
  const s = await figma.getStyleByIdAsync(id);
  if (!s) return undefined;
  if (!(s.key in sk)) sk[s.key] = Object.keys(sk).length;
  return sk[s.key];
};
const ck = {};
const cid = (k) => {
  if (!(k in ck)) ck[k] = Object.keys(ck).length;
  return ck[k];
};

const ser = async (n) => {
  if (n.visible === false) return null;
  const o = {};
  if (n.type === "TEXT") {
    o.t = "T";
    o.s = n.characters;
    const k = await styleKey(n.textStyleId);
    if (k !== undefined) o.ts = k;
    o.fi = paints(n.fills);
    if (n.textAutoResize !== "WIDTH_AND_HEIGHT") {
      o.ar = n.textAutoResize[0];
      o.w = Math.round(n.width);
    }
    if (n.layoutSizingHorizontal === "FILL") o.sh = "FILL";
    return o;
  }
  if (n.type === "INSTANCE") {
    o.t = "I";
    o.k = cid((await n.getMainComponentAsync()).key);
    o.w = Math.round(n.width);
    o.h = Math.round(n.height);
    // Overrides by child-index path: 0 = hidden, "#n" = swapped component, string = text.
    const ov = [];
    const rec = async (m, path) => {
      if (!("children" in m)) return;
      for (let i = 0; i < m.children.length; i++) {
        const c = m.children[i];
        const p = [...path, i];
        if (c.visible === false) {
          ov.push([p.join("."), 0]);
          continue;
        }
        if (c.type === "TEXT") ov.push([p.join("."), c.characters]);
        else if (c.type === "INSTANCE") {
          ov.push([p.join("."), "#" + cid((await c.getMainComponentAsync()).key)]);
          await rec(c, p);
        } else await rec(c, p);
      }
    };
    await rec(n, []);
    if (ov.length) o.ov = ov;
    if (n.layoutSizingHorizontal === "FILL") o.sh = "FILL";
    return o;
  }
  if (["RECTANGLE", "ELLIPSE", "VECTOR", "LINE"].includes(n.type)) {
    o.t = n.type === "ELLIPSE" ? "E" : "R";
    o.w = Math.max(1, Math.round(n.width));
    o.h = Math.max(1, Math.round(n.height));
    o.fi = paints(n.fills) || paints(n.strokes);
    if (n.cornerRadius && n.cornerRadius !== figma.mixed) o.r = n.cornerRadius;
    if (n.layoutSizingVertical === "FILL") o.sv = "FILL";
    return o;
  }
  o.t = "F";
  o.n = n.name;
  o.w = Math.round(n.width);
  o.h = Math.round(n.height);
  if ("layoutMode" in n && n.layoutMode !== "NONE") {
    o.lm = n.layoutMode[0];
    o.is = n.itemSpacing;
    const pd = [n.paddingTop, n.paddingRight, n.paddingBottom, n.paddingLeft];
    if (pd.some((x) => x)) o.pd = pd;
    if (n.primaryAxisAlignItems !== "MIN") o.pa = n.primaryAxisAlignItems;
    if (n.counterAxisAlignItems !== "MIN") o.ca = n.counterAxisAlignItems;
    o.sz = n.primaryAxisSizingMode[0] + n.counterAxisSizingMode[0];
    if (n.layoutWrap === "WRAP") o.wr = n.counterAxisSpacing;
  }
  if ("fills" in n) o.fi = paints(n.fills);
  if ("strokes" in n) {
    o.st = paints(n.strokes);
    if (o.st) o.sw = n.strokeWeight;
  }
  if (n.cornerRadius) o.r = n.cornerRadius === figma.mixed ? n.topLeftRadius : n.cornerRadius;
  if (n.layoutSizingHorizontal === "FILL") o.sh = "FILL";
  if (n.layoutSizingVertical === "FILL") o.sv = "FILL";
  if ("children" in n) {
    o.c = [];
    for (const c of n.children.slice(0, LIMIT[n.id] ?? 999)) {
      const x = await ser(c);
      if (x) o.c.push(x);
    }
  }
  return o;
};

const parts = [];
for (const id of NODE_IDS) parts.push(await ser(await figma.getNodeByIdAsync(id)));
return JSON.stringify({ parts, ck: Object.keys(ck), sk: Object.keys(sk) });
