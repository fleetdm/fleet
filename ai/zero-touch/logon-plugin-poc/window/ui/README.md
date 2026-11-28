Assets for `ztwindow`, copied to `C:\ProgramData\FleetZT\ui\` with `qr.png`. Rendered from Fleet's own sources:

- `success.png`, `error.png`, `pending.png`: `frontend/components/icons/{Success,Error,Pending}.tsx` with Fleet's status colors.
- `file-ps1.png`: `frontend/components/graphics/FilePs1.tsx`.
- `7zip.png`: `frontend/pages/SoftwarePage/components/icons/png/7Zip.png`. `chrome.png`: `ChromeApp.tsx` in the same folder.
- `fleet-logo.png`: `website/assets/images/press-kit/fleet-logo-dark.svg`.
- Inter (not copied here): `assets/fonts/inter/Inter-{Regular,Semibold}.woff` converted to TTF with fontTools, since GDI+ can't load WOFF.

SVGs were rendered with `rsvg-convert` on the rig host.
