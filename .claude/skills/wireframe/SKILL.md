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
3. Patch what's missing using [reference/library.md](reference/library.md), which lists the known unpublished components and what to use instead.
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

Run every item in [reference/checklist.md](reference/checklist.md) against the code, one screen at a time, and screenshot each section. Fix what fails, then check again. Bugs a designer can spot at a glance are the most common reason a draft gets rejected.

## 7. Hand it off

Give the user the file link and a short list of what's in it, one line per section. Say what you couldn't match, such as an unpublished component or a guessed state. Remind them it's a draft.

Then offer to add the link to the issue. Always fetch the live issue body before you edit it, and change only the UI line.
