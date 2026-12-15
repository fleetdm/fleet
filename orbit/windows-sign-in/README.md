# Windows sign-in screen components

What fleetd puts on the Windows sign-in screen for Windows zero-touch setup (`orbit/pkg/zerotouch`). Shipped together as the `windows-sign-in` TUF target (`windows-sign-in.tar.gz`, extracted to `windows-sign-in/`).

- `credential-provider`: `fleet_credential_provider.dll`, a credential provider and credential provider filter (one COM class, `{1432F3C6-8A31-4495-B9CB-18FF99EBC971}`). While setup runs it's the only thing offered at the sign-in screen and keeps its password fields hidden. When fleetd says setup is done, it asks the end user to choose a password, creates their local account and signs them in. fleetd registers and unregisters it, and talks to it through `sign-in.json` next to the DLL.
- `sign-in-view`: `fleet-sign-in-view.exe`, a WebView2 window that fleetd's broker runs as a hidden low-privilege account on the sign-in desktop. It shows Fleet's sign-in page, then the setup page, from the configuration fleetd writes, and nothing else.

## Build

Release builds use the MSVC toolchain, so the view links Microsoft's WebView2 loader statically and ships as one file:

```
cargo build --release --target x86_64-pc-windows-msvc
cargo build --release --target aarch64-pc-windows-msvc
```

Linting needs no Windows machine: `cargo clippy --locked --all-targets --target x86_64-pc-windows-msvc -- -D warnings` works from Linux or macOS, as CI runs it (also for `aarch64-pc-windows-msvc`). The lint policy is in `Cargo.toml` (`[workspace.lints]`): production code doesn't unwrap, expect or panic, because both binaries run in or next to the Windows sign-in process. Dependencies are checked with [cargo-deny](https://github.com/EmbarkStudios/cargo-deny): `cargo deny --locked check` (configured in `deny.toml`).

Unit tests run on Windows: `cargo test`.

## Release

`.github/workflows/test-windows-sign-in.yml` lints, tests and builds both architectures on every change. `.github/workflows/build-windows-sign-in.yml` releases them from a `windows-sign-in-v*` tag: it builds both architectures, signs the DLL and the executable, and packages `windows-sign-in.tar.gz` for TUF.
