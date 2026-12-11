---
name: wireframe
description: Draft realistic Figma wireframes for a Fleet GitHub issue using Fleet's product design system, laid out like a Fleet designer's file (starter-template pages, full-page screens in gray sections, modals and short dev notes beside them). Use whenever someone asks to "wireframe", "mock up", "draft the UI", "make a Figma file for", or "spin up designs for" a fleetdm/fleet issue or feature, even if they never say "skill" or "Figma file". Not for editing the design system library itself or for turning Figma into code.
argument-hint: "<issue-number-or-url>"
---

# Wireframe a Fleet issue

Draft wireframes for: $ARGUMENTS

The goal is a draft a product designer can pick up and polish. It should look like a real designer's file: real Fleet screens built from library components, with every state the issue needs. It's a first draft, not a final design. Say so when you hand it off.

Load the Figma `figma-use` and `figma-generate-design` skills before your first `use_figma` call.

## 1. Understand the change

- Read the issue (`gh issue view <n> --repo fleetdm/fleet`). List every screen, modal, and state the change touches, and note what's new on each.
- For each screen, read its frontend code under `frontend/pages/` and `frontend/components/`. Note:
  - which cards and fields it shows, in what order, and which ones are conditional
  - the tab list and which tabs carry count badges
  - button variants and icons
  - empty states and help text
- If the issue is ambiguous about a UI decision, ask the user before building. Don't invent product behavior.

## 2. Create the file

Never ask the user to duplicate a template. Create the file and build it so it matches a duplicate of "[TEMPLATE] Starter file".

1. Call `whoami` to get the plan key. Then call `create_new_file` with `editorType: "design"` and a name like `#<number> <issue title>`.
2. Run [scripts/setup-file.js](scripts/setup-file.js) with `use_figma`, after filling in the issue number and name. It creates the template's pages in order, plus the cover:
   - ✅ Ready
   - ℹ️ Cover
   - ---
   - ------ ⬇️ NOT FOR DEVELOPMENT ⬇️ ------
   - 🚧 Scratchpad
3. Build every screen on the ✅ Ready page.

## 3. Find the newest source screens

Don't build Fleet pages from scratch, and don't copy from whichever file you happen to know. Old files carry old UI. Real examples of stale UI from an older copy:
- "OS settings" in the host summary, after it had moved to a tab
- text-only buttons, after they had become bordered `secondary` buttons
- a card that no longer exists

For each page you need:

1. Find recently updated issues that touch that page, then pull their Figma links:
   ```bash
   gh search issues --repo fleetdm/fleet "<page name>" --sort updated --limit 40 --json number,title,updatedAt
   ```
   ```bash
   gh issue view <n> --repo fleetdm/fleet --json body -q .body | grep -o 'https://www.figma.com/[^ )"]*'
   ```
2. Open the newest file's ✅ Ready page. Find the page frame and screenshot it (`get_screenshot`).
3. Compare it against the code you read in step 1. If the newest file is still out of date somewhere, the code wins.

## 4. Rebuild screens from library components

You can't copy nodes between files, so capture the source screen's structure and rebuild it from library components in your file:

1. Run [scripts/capture.js](scripts/capture.js) against the **source** file. It returns a compact JSON spec (frames, text, and instances with overrides) plus the component and style keys it found. Keep each capture under about 20 KB by limiting long lists (see `LIMIT` in the script).
2. Paste that JSON into [scripts/rebuild.js](scripts/rebuild.js) and run it against **your** file. It rebuilds the screen inside a section on the ✅ Ready page. It also reports components it couldn't import.
3. Patch what's missing using the library notes at the end of this file.
4. Make the change the issue asks for on top of the rebuilt screen.

For components the library has (buttons, dropdowns, text fields, radios, tags, modals, tables, icons), use `search_design_system` and import them. Don't draw boxes and text that imitate a component.

## 5. Lay out the file the way Fleet designers do

- **Sections:** one section per screen, named after the page path (for example, `Hosts > Host details`). Give each section a gray fill (#E2E4EA) so white screens stand out.
- **Screens:** 1600px-wide, full-page frames that include the top nav. Show every state the issue needs, such as default, open dropdown, error, and empty.
- **Modals:** place them next to the screen that opens them, inside the same section. Match an existing modal's layout. For example, a new "View all" list modal should look like the Vitals modal.
- **Dev notes:** use the library's Dev note component, placed outside the screen and pointing at the element. Keep them short and imperative, one or two lines. Look at what real designer notes say:
  - "Add item in dropdown menu."
  - "Close modal on resend."
  - "Similar to the Vitals modal."
  Don't explain the feature, restate the issue, or describe obvious behavior.
- **Copy:** use the exact strings the app uses, or the strings the issue specifies.

## 6. Check every screen before you hand it off

Run every item in the checklist below against the code, one screen at a time, and screenshot each section. Fix what fails, then check again. Bugs a designer can spot at a glance are the most common reason a draft gets rejected.

Check each screen against its frontend code, not just by eye. Screenshot every section with `node.screenshot()`; `get_screenshot` sometimes renders stale.

### Layout
- [ ] Each screen has its own gray (#E2E4EA) section. Sections don't overlap.
- [ ] Screens are 1600px wide and include the top nav.
- [ ] Modals and other states sit beside their screen, in the same section.
- [ ] No text wraps one character per line, overflows its container, or overlaps other text.

### Matches the code
- [ ] The right top nav item is active (match the route regex in `navItems.ts`).
- [ ] The tab list, tab order, and count badges match the page (for example, Controls shows the failed count).
- [ ] Cards, fields, and their order match the code. Conditional fields only show when their condition fits the example data.
- [ ] Button variants and icons match the code (`secondary`, `subdued`, `small`, icon before).
- [ ] Status cells use the code's icons and colors, not dots from older wireframes.
- [ ] Tables have every column, including the Actions column.
- [ ] Help text and empty states use the code's strings, or the new strings the issue specifies.

### Forms and states
- [ ] An open dropdown menu is as wide as its field, and the selected option uses the Active state.
- [ ] Entered values use the text color (#192147). Placeholders use gray.
- [ ] Buttons (Save, Cancel, Done) are present, even when an open menu covers them.
- [ ] No component shows a default label like "Label" or "Button".

### Dev notes
- [ ] Each note points at the element it's about.
- [ ] One or two short, imperative lines each.
- [ ] Every claim in a note is true on the screen (for example, if a note says "sorted A–Z", the list is sorted).

## 7. Hand it off

Give the user the file link and a short list of what's in it, one line per section. Say what you couldn't match, such as an unpublished component or a guessed state. Remind them it's a draft.

Then offer to add the link to the issue. Always fetch the live issue body before you edit it, and change only the UI line.

## Library notes

Library: "🧩 Product design system". Search it with `search_design_system` and pass its library key in `includeLibraryKeys`. Get the key from `get_libraries`.

### Components used most

| Component | Key | Notes |
| --- | --- | --- |
| Button (set) | `792494d986ea000cd67ef378b64ad92f5cfb05e8` | Set the label with the `Label#5035:6` property. Swap the icon with `Icon instance#5035:107`. |
| Tag (FKA Pill) (set) | `2f6098ab44d9435062f52b7b98b81e19299a4f34` | Use for label pills. |
| Text field (set) | search "Text field" | `Label#1365:0`, `showHint#1365:1`. |
| Dropdown field (set) | search "Dropdown field" | Set `Open=Open` for an open menu. Options have `Behavior=Normal/Hover/Active`. |
| Radio (set) | search "Radio" | `Label#20:8`. |
| Modal (set) | search "Modal" | |
| Tabs (Primary) | search "Tabs (Primary)" | |
| Dev note (set) | search "Dev note" | `Direction=Left/Up/Down/Right`. |
| Page Header (set) | `64a9bc769b1ea4977c3273cd393f83a84547be24` (`Type=Default` variant) | Back link, title, description, and header buttons. Toggle with `Show back link`, `Show description`, and `Show buttons`. |
| Cover | `a9159b2e471f874232375ef0d62b649e78984aa6` | Used by `setup-file.js`. |

Icons: `icon/error` `24e6fef2cdee1ac54972c204a25d248256b587df`, `icon/success-filled` `e08abacfff0c37e95e7a49e80dfd2f2fc47adada`, `icon/success` `bf032daab4184499bbe3f1cff3114e314ec494d7`, `icon/retry` `079c357e282a0ab117eca84d59e21ee2dd28e8a6`, `icon/refetch` `347f49c00da860d593e010fb12d3778b0d4f8b2e`, `icon/edit` `1261a57538872d574cd6c0bc9e8d1535ebd564fa`.

### Known gaps and workarounds

Remove a row here once the library publishes a fix.

| Gap | Workaround |
| --- | --- |
| **Refetch** is an old standalone component that isn't published. | Use Button `Type=Secondary` with `icon/refetch`. |
| **Actions** dropdown button isn't published. | Use Button `Type=Primary` with a chevron icon. |
| The old **label pill** isn't published. | Use Tag (FKA Pill). |
| Older nav item, tab, and small button variants don't import by key. | `rebuild.js` maps them to the published sets (`KM`). Add new keys there when `missing` lists them. |
| The **Dropdown menu** is locked at 234px and doesn't follow the field width. | Detach the menu, resize it to the field width, and set each option to Fill. |
| **Status icons** (`icon/success-filled`, `icon/success`, `icon/error`) import gray. | Recolor them: green `#3DB67B` for success, red `#D66C7B` for error. |
| Tabs with a count badge can't drop the badge without detaching. | Detach the tab instance. |
