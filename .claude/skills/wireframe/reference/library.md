# Product design system: keys and known gaps

Library: "🧩 Product design system". Search it with `search_design_system` and pass its library key in `includeLibraryKeys`. Get the key from `get_libraries`.

## Components used most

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

## Known gaps and workarounds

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
