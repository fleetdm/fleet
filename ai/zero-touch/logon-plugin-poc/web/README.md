# ztweb: Fleet's web setup page on the sign-in screen

Iterations 5 to 7 of the flow C POC. Instead of the native window, the sign-in screen shows Fleet's existing pages in WebView2, run by a dedicated hidden low-privilege account: in iteration 6 Fleet's end user authentication page and the IdP's sign-in, then the setup page (`/device/<token>?setup_only=1`). Results are in [../results.md](../results.md).

- `main.go`: `ztweb prepare | broker | view | cleanup | dismiss` (see the header comment). The agent runs `prepare` and then `broker prewarm` during OOBE, so WebView2's first start (44 to 55 s on a fresh device) happens before the sign-in screen. The prewarm also loads Fleet's `/login` page once, so the frontend bundle is in the HTTP cache.
- Sign-in step, iterations 6 and 7: the agent publishes Fleet's end user authentication page, `/mdm/sso?initiator=setup_experience&host_uuid=<SMBIOS UUID>`, and the end user signs in with the IdP in the view. When the view sees the IdP callback (`/mdm/sso/callback`), it shows `ui/signed-in.html` instead of Fleet's "You may now close this window" and drops a `signed-in` marker for the agent. In iteration 7 (the default) the host is already enrolled in a hold fleet and the agent waits for Fleet to release it; with `C:\ProgramData\FleetZT\eua-signin` it's iteration 6, where fleetd enrolls only after the sign-in.
- `ui/signin.html`: the iteration 5 sign-in step (QR code; the agent uses it when `C:\ProgramData\FleetZT\qr-signin` exists). The view serves `ui/` from `C:\ProgramData\FleetZT\ui` as `https://fleet-setup.local/`.
- Keys: Tab, Enter, Space, arrows, Backspace, Delete, Home, End, Shift, Caps Lock and Esc work, enough to fill in a sign-in form. Ctrl and Alt combinations (so no paste) and function keys are dropped.
- When the view closes, the broker sends one Ctrl key press to the sign-in desktop: LogonUI went back to its lock screen while the view covered it, and Ctrl lifts it without typing anything (Shift doesn't). `ztweb dismiss [ctrl|shift|space|esc|enter|click]` does the same on its own (SYSTEM, on the sign-in desktop).
- `go-webview2.patch`: changes to `github.com/jchv/go-webview2` (upstream misreads failure HRESULTs; adds a getter for the `ICoreWebView2` pointer).

## Build

The module lives in `tmp/zt/wv2` (`go.mod` replaces `github.com/jchv/go-webview2` with `./lib`, a copy of the upstream module with the patch applied):

```
cp ai/zero-touch/logon-plugin-poc/web/main.go tmp/zt/wv2/ztweb/main.go
cd tmp/zt/wv2 && GOOS=windows GOARCH=amd64 go build -ldflags -H=windowsgui -o ../ztweb.exe ./ztweb
```

The agent switches to web mode when `C:\ProgramData\FleetZT\ztweb.exe` exists.

## What the broker sets up, and why

Each grant goes to the view's logon SID (one logon session, `S-1-5-5-x-y`), not to the account, and is revoked when the view closes.

| Object | Access | Why |
|---|---|---|
| `winsta0` | read attributes, global atoms, exit Windows | Without `WINSTA_EXITWINDOWS`, user32 fails to initialize ("DLL initialization routine failed"). Clipboard, screen reading and the rest aren't needed |
| `Winlogon` desktop | read and write objects, create windows and menus, enumerate | No hooks or journaling (keyloggers) and no switching desktops |
| `\Sessions\<n>\BaseNamedObjects` | query, traverse, create objects and subdirectories | Until a user signs in, only SYSTEM can create named objects in the session. Chromium's profile lock needs a named mutex ("Failed to create a ProcessSingleton") |

The view's job is kill-on-close with no UI restrictions (any of them makes the renderers exit). At the sign-in screen it also sets a below normal priority class: on a machine without a GPU, Chromium renders in software and at normal priority starved setup itself (iteration 6, `e2e7`). The prewarm runs at normal priority, since below normal made it time out creating WebView2 during busy OOBE.

Rig-only overrides: `ZTWEB_WINSTA`, `ZTWEB_DESK` (hex masks), `ZTWEB_LOGON=interactive`, `C:\ProgramData\FleetZT\browser-args.txt` (extra Chromium flags), `web-mode.txt` (agent: broker mode), `qr-signin` (agent: iteration 5's QR page and faked sign-in instead of the IdP), `eua-signin` (agent: iteration 6's flow).
