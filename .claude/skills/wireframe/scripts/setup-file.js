// Run with use_figma on a newly created design file.
// Builds the pages and cover of "[TEMPLATE] Starter file" so the file matches a duplicate.
// Fill in ISSUE_NUMBER and ISSUE_NAME before running.
const ISSUE_NUMBER = "#00000";
const ISSUE_NAME = "Issue title";

const COVER_KEY = "a9159b2e471f874232375ef0d62b649e78984aa6"; // Product design system > Cover

const first = figma.root.children[0];
first.name = "✅ Ready";
const names = ["ℹ️ Cover", "---", "------ ⬇️ NOT FOR DEVELOPMENT ⬇️ ------", "🚧 Scratchpad"];
const pages = { "✅ Ready": first };
for (const n of names) {
  const p = figma.createPage();
  p.name = n;
  pages[n] = p;
}
["✅ Ready", ...names].forEach((n, i) => figma.root.insertChild(i, pages[n]));

const coverPage = pages["ℹ️ Cover"];
await figma.setCurrentPageAsync(coverPage);
const frame = figma.createFrame();
frame.name = "Cover";
frame.resize(1600, 960);
frame.fills = [];
coverPage.appendChild(frame);
const cover = (await figma.importComponentByKeyAsync(COVER_KEY)).createInstance();
frame.appendChild(cover);
cover.x = 0;
cover.y = 0;
for (const t of cover.findAllWithCriteria({ types: ["TEXT"] })) {
  for (const s of t.getStyledTextSegments(["fontName"])) await figma.loadFontAsync(s.fontName);
}
const props = cover.componentProperties;
const key = (prefix) => Object.keys(props).find((k) => k.startsWith(prefix));
cover.setProperties({ [key("Issue number")]: ISSUE_NUMBER, [key("Issue name")]: ISSUE_NAME });

return {
  pages: figma.root.children.map((p) => ({ id: p.id, name: p.name })),
  coverFrame: frame.id,
};
