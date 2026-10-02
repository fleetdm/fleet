# fma-seeding

Writes `manifest_commits.txt`, one row per change to a Fleet-maintained app manifest in `ee/maintained-apps/outputs`:

```
commit date slug version
```

`commit` is the newest commit that gave the manifest that content. A manifest changes without its version changing whenever a script, query or installer URL is edited, so the same `slug version` pair can appear on several commits. Rows are grouped by slug, newest commit first.

Manifests laid out as `outputs/<platform>/<app>.json` (before March 2025) are left out, since a server today requests `<app>/<platform>.json`.

## Regenerating

```sh
go run ./tools/software/fma-seeding -to HEAD
```

`-to` takes any commit, branch or tag. It only reads git history and takes about three seconds.

## Looking up a commit

Newest version:

```sh
grep ' slack/darwin ' tools/software/fma-seeding/manifest_commits.txt | head -1
```

```
e0d00789c1d5ff31f70a4d3ed48beec93c8fbdf3 2026-09-01 slack/darwin 4.52.155
```

One row per version, newest commit for each:

```sh
grep ' 010-editor/darwin ' tools/software/fma-seeding/manifest_commits.txt | awk '!seen[$4]++'
```

```
5ad52ed2787bc73a8b5b59c1c103350c8f1a11c7 2026-08-31 010-editor/darwin 16.0.4
3dfb34c380a551e94e21985d1bb84d6e2f32551f 2026-01-20 010-editor/darwin 16.0.3
92b64aa307e4763a1d0f24de1b00d5e60d924682 2026-01-06 010-editor/darwin 16.0.2
```

A specific version:

```sh
grep ' slack/darwin 4.51.191$' tools/software/fma-seeding/manifest_commits.txt
```
