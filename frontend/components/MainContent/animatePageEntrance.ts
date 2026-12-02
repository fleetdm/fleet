export const PAGE_ENTER_DURATION_MS = 750;
export const PAGE_ENTER_STEP_MS = 100;
export const PAGE_ENTER_EASING = "cubic-bezier(0.2, 0.8, 0.2, 1)";
// Pages without the staggered entrance fade in like a tab switch.
const PAGE_FADE_MS = 300;
// Later rows share the last delay so tall pages don't take ages to settle.
const MAX_ROW_STEPS = 6;
// Within a row, blocks follow each other left to right by this much.
const IN_ROW_STEP_MS = 40;
const MAX_IN_ROW_STEPS = 3;
// How far down through plain layout wrappers to look for blocks.
const MAX_DEPTH = 4;
// Blocks whose tops are this close count as one row.
const ROW_TOLERANCE_PX = 16;
// Smaller than this is a visually hidden helper (e.g. screen reader text).
const MIN_BLOCK_PX = 4;

const SKIP_SELECTOR =
  ".page-loading-spinner, .main-content--animation-disabled, script, style";
// Always one block, even though they're plain wrappers: a tab bar's tabs
// should arrive together.
const UNIT_SELECTOR = ".react-tabs__tab-list, [role='tablist']";

const isTransparent = (s: CSSStyleDeclaration) =>
  (s.backgroundColor === "rgba(0, 0, 0, 0)" ||
    s.backgroundColor === "transparent") &&
  s.backgroundImage === "none" &&
  s.boxShadow === "none" &&
  ["Top", "Right", "Bottom", "Left"].every(
    (side) =>
      s.getPropertyValue(`border-${side.toLowerCase()}-style`) === "none" ||
      parseFloat(s.getPropertyValue(`border-${side.toLowerCase()}-width`)) === 0
  );

const hasOwnText = (el: Element) =>
  Array.from(el.childNodes).some(
    (n) => n.nodeType === Node.TEXT_NODE && !!n.textContent?.trim()
  );

/**
 * A page's visual blocks: cards, tables, controls, and text. Plain layout
 * wrappers (no background, border, or shadow) are looked through so a page
 * that wraps everything in one div still enters piece by piece.
 */
const findBlocks = (root: HTMLElement): HTMLElement[] => {
  const blocks: HTMLElement[] = [];
  const visit = (el: HTMLElement, depth: number) => {
    if (el.matches(SKIP_SELECTOR)) return;
    const s = getComputedStyle(el);
    if (s.display === "none" || s.position === "fixed") return;
    const rect = el.getBoundingClientRect();
    if (rect.width < MIN_BLOCK_PX || rect.height < MIN_BLOCK_PX) return;

    const children = Array.from(el.children) as HTMLElement[];
    const isWrapper =
      depth < MAX_DEPTH &&
      children.length > 0 &&
      !el.matches(UNIT_SELECTOR) &&
      isTransparent(s) &&
      !hasOwnText(el) &&
      !/^(svg|img|table|button|input|select|textarea|a|h\d|p|label)$/i.test(
        el.tagName
      );
    if (isWrapper) {
      children.forEach((c) => visit(c, depth + 1));
    } else {
      blocks.push(el);
    }
  };
  (Array.from(root.children) as HTMLElement[]).forEach((c) => visit(c, 0));
  return blocks;
};

/**
 * Page entrance. Card layouts that opt in (`staggered`, e.g. the dashboard)
 * get each block fading and lifting in, row by row from the top, with a
 * lighter left-to-right stagger within each row. Every other page fades in
 * as a whole. Runs before paint, while the page is still hidden, so nothing
 * shows early. `backwards` keeps blocks hidden during their delay without
 * leaving a transform behind (a leftover transform would trap
 * position: fixed descendants such as modals).
 */
const animatePageEntrance = (root: HTMLElement, staggered: boolean): void => {
  if (window.matchMedia?.("(prefers-reduced-motion: reduce)")?.matches) return;

  if (!staggered) {
    (Array.from(root.children) as HTMLElement[])
      .filter((el) => !el.matches(SKIP_SELECTOR))
      .forEach((el) => {
        el.style.animation = `fade-in ${PAGE_FADE_MS}ms ease-out backwards`;
      });
    return;
  }

  const placed = findBlocks(root)
    .map((el) => {
      const r = el.getBoundingClientRect();
      return { el, top: r.top, left: r.left };
    })
    .sort((a, b) => a.top - b.top);

  const rows: typeof placed[] = [];
  placed.forEach((block) => {
    const row = rows[rows.length - 1];
    if (row && block.top - row[0].top <= ROW_TOLERANCE_PX) {
      row.push(block);
    } else {
      rows.push([block]);
    }
  });

  rows.forEach((row, rowIndex) => {
    row
      .sort((a, b) => a.left - b.left)
      .forEach(({ el }, i) => {
        const delay =
          Math.min(rowIndex, MAX_ROW_STEPS) * PAGE_ENTER_STEP_MS +
          Math.min(i, MAX_IN_ROW_STEPS) * IN_ROW_STEP_MS;
        el.style.animation = `main-content-enter ${PAGE_ENTER_DURATION_MS}ms ${PAGE_ENTER_EASING} ${delay}ms backwards`;
      });
  });
};

export default animatePageEntrance;
