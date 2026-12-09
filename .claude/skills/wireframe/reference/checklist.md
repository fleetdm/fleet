# Pre-handoff checklist

Check each screen against its frontend code, not just by eye. Screenshot every section with `node.screenshot()`; `get_screenshot` sometimes renders stale.

## Layout
- [ ] Each screen has its own gray (#E2E4EA) section. Sections don't overlap.
- [ ] Screens are 1600px wide and include the top nav.
- [ ] Modals and other states sit beside their screen, in the same section.
- [ ] No text wraps one character per line, overflows its container, or overlaps other text.

## Matches the code
- [ ] The right top nav item is active (match the route regex in `navItems.ts`).
- [ ] The tab list, tab order, and count badges match the page (for example, Controls shows the failed count).
- [ ] Cards, fields, and their order match the code. Conditional fields only show when their condition fits the example data.
- [ ] Button variants and icons match the code (`secondary`, `subdued`, `small`, icon before).
- [ ] Status cells use the code's icons and colors, not dots from older wireframes.
- [ ] Tables have every column, including the Actions column.
- [ ] Help text and empty states use the code's strings, or the new strings the issue specifies.

## Forms and states
- [ ] An open dropdown menu is as wide as its field, and the selected option uses the Active state.
- [ ] Entered values use the text color (#192147). Placeholders use gray.
- [ ] Buttons (Save, Cancel, Done) are present, even when an open menu covers them.
- [ ] No component shows a default label like "Label" or "Button".

## Dev notes
- [ ] Each note points at the element it's about.
- [ ] One or two short, imperative lines each.
- [ ] Every claim in a note is true on the screen (for example, if a note says "sorted A–Z", the list is sorted).
