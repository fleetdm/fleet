---
name: editing-release-demos
description: "Use when editing a Fleet release demos call recording for YouTube: redacting sensitive on-screen info (public IPs, tokens, secrets, tunnel URLs, personal emails, phone numbers, customer names), cutting technical difficulties, tightening pacing, or adding on-screen corrections before upload."
effort: high
---

# Editing release demos

## Overview

Turn a raw release-demos recording (video + transcript) into a YouTube-ready MP4: cut dead air and technical difficulties, blur sensitive on-screen info, cut spoken customer names. One ffmpeg pass renders it, and verification happens on the **rendered output**.

**Core principle: lock the timeline, redact, then OCR the output you actually rendered, and repeat until the OCR sweep is clean.** Eyeballing contact sheets misses exposures every time. On one edit it missed about 15, including a live Bearer token, which the OCR sweep caught before the video was published.

"The owner" below is the person who asked for the edit.

## Where files go (never in this repo)

This repo is public. The raw recording, extracted frames, OCR text, and `EDIT-DECISIONS.md` all hold unredacted secrets, and the media runs to several GB per release. **Nothing this skill reads or writes, apart from the skill's own files, goes inside the Fleet repo or any other git repo.**

- **Demos directory (`D`):** a local directory outside every git repo. Ask the owner where theirs is. If they don't have one, create `~/release-demos`. No spaces in the path (`inputs.txt` is expanded unquoted).
- Check it before the first write: `git -C "$D" rev-parse --is-inside-work-tree` must fail. `build_filter.py`, `ocr_pass.sh` and `tile.py` refuse a work dir inside a git repo, but ffmpeg doesn't, so **give ffmpeg absolute paths for every input and output**. A relative output path lands in the repo the session runs from.
- Layout, one directory per release:

  ```
  D/<version>/
    source/                              raw recording (.mp4) + transcript (.txt)
    work/                                W: cuts.txt, blurs.txt, overlays.txt, frames, OCR, renders
    EDIT-NOTES.md                        optional: presenter requests collected before editing
    EDIT-DECISIONS.md                    the edit decision list (deliverable)
    release-demos-<version>-edited.mp4   the deliverable
  ```

- Earlier releases' `EDIT-DECISIONS.md` files in `D` are the best examples of the expected output. Read the latest one if it's there.
- Don't paste `EDIT-DECISIONS.md` content, frames or OCR lines into an issue, PR, or public channel. They quote the secrets they describe.

In the commands below, `S` is the absolute path of this skill's `scripts/` directory and `W` is the absolute path of `D/<version>/work`.

## Requirements

- A **local** Claude Code session on a Mac: OCR uses Apple's Vision framework and the encode uses VideoToolbox. Cloud sessions, claude.ai/code, Cowork and the Chat tab run on Linux without the recording, so stop and say so if you're in one.
- Start the session in the Fleet repo so the skill loads, and give it access to the demos directory. CLI: `claude --add-dir <D>` or `/add-dir <D>`. Desktop app (Code tab, local session): **+** next to the prompt box, then **Add folder**.
- `ffmpeg` 9 or later (`brew install ffmpeg`), `python3` with Pillow (`pip3 install pillow`), and the Xcode Command Line Tools for `swiftc` (`xcode-select --install`).
- You can't hear audio. The owner listens to the seams at the end.

## Workflow (order is mandatory)

Keep the edit as data in `W`: `cuts.txt`, `blurs.txt`, optional `overlays.txt` (formats documented in `scripts/build_filter.py`). All times are **source** seconds.

0. **Get the sources.** The owner downloads the video and transcript of the "Release demos!" call from Gong into `D/<version>/source/`. Read `EDIT-NOTES.md` if it exists: presenters sometimes ask for a specific redaction after the call.
1. **Read the transcript end-to-end.** Flag spoken customer names (cut them; `customer-*` GitHub labels are public pseudonyms, so leave those), technical difficulties, restarts, handoff gaps, and the release version and codename the host announces.
2. **Build the cut list and FREEZE it.**
   - Cold open: start right after the host's "and scene", on "Welcome to Fleet…". Some calls have no "and scene" and start straight on "All right. Welcome everyone".
   - Ending: end before the view switches to another camera. Find the switch by sampling the last 5s.
   - Troubleshooting, share prep, video-loading gaps, silent waits ≥ ~4s. Leave ~1s of breathing room and snap boundaries into silences: `-af silencedetect=noise=-30dB:d=0.35`.
   - For **word-level** boundaries ("start after X"), run `ffmpeg -ss T-7 -t 15 -i SRC -vn -af silencedetect=noise=-32dB:d=0.12 -f null -` and map the speech bursts onto the transcript's words. Reported times are relative to the window, so add T-7.
3. **Hunt blur targets** (only after the cut list is frozen). OCR the source first: `ocr_pass.sh` + `sweep.py` on the raw source, in a second work dir with an empty `cuts.txt`, gives blur targets with boxes and times, and is faster than contact sheets. Then 1fps strips of risky segments (`tile.py`). See "What leaks" below.
4. **Measure boxes on FULL-RES frames.** Pages scroll and windows move, so cover every state. Add a separate box per window layout.
5. **Render:** `python3 "$S/build_filter.py" "$W"`, then the ffmpeg command in its docstring, writing `$W/render-tmp.mp4`. Apply faststart afterwards as a separate `-c copy -movflags +faststart` remux, never inside the encode.
6. **Verify by OCR (loop):**
   - Run `bash "$S/ocr_pass.sh" "$W/render-tmp.mp4" "$W"`, then `python3 "$S/sweep.py" "$W" "$W/ocr.tsv"`.
   - **Read every cluster and every token line.** Anything holding a *value* gets a box: pad ~15px and ~2s, measure on a full-res frame, and use a separate box per layout.
   - **Grep `ocr.tsv` for every string you blurred** (tunnel hosts, token prefixes, domains, IPs). The sweep's harmless-match rules can hide a real hit, and a one-second status-bar hover is easy to miss.
   - Re-render and re-sweep. Expect 3–4 passes.
   - **Clean** means the pattern section prints `CLEAN` and every token line has a written verdict in EDIT-DECISIONS.md: blurred, or harmless and why.
   - OCR misses tiny text (DevTools JSON), so also check those blur regions by eye at 1fps.
   - Blurs are in source time, so a late cut needs no re-marking. Just re-render and re-sweep.
7. **Check every cut seam** (`python3 "$S/timemap.py" "$W" seams`) for black or wrong frames, and measure A/V sync on the render at 3 or more points (match a video frame, cross-correlate 3 s of audio).
8. **Deliver:**
   - `D/<version>/release-demos-<version>-edited.mp4`
   - **If a live token, cookie or secret was on screen**, put a ROTATE table at the top of EDIT-DECISIONS.md and tell the owner to have each one rotated. The raw recording still has it.
   - `D/<version>/EDIT-DECISIONS.md`, containing:
     - every cut and blur, with blur times in output time (`timemap.py W blurs`)
     - what you deliberately left in, including each sweep token verdict
     - optional decisions for the owner
   - Ask the owner to listen to the seams and any word-timed overlay.
   - Run `git status --short` in the Fleet repo and confirm the edit added nothing to it.
   - The video is published on Fleet's YouTube channel as "Release demo - X.Y.0" in the Releases playlist.

## What leaks (OpenBlur masks hostnames/serials, but misses these)

- "Public IP address" in host vitals, including the end user's **My device** page inside VMs.
- Tunnel URLs (`*.ngrok.app`): address bar, hover status bar, MDM server URL vitals, fleetd profile `FleetURL`, DevTools Request URL **and `:authority` header**.
- **Bearer tokens and session cookies:** "copy as curl" output, DevTools request headers, `.env` files, and `--header "Authorization: Bearer …"` typed in a terminal.
- `EnrollSecret` values in the fleetd configuration profile, in curl bodies, and in `enroll_secret=` enrollment URLs.
- IPs in server logs (`ip_addr=`, `x_for_ip_addr=`) and API JSON (`public_ip`).
- Personal emails: host list "User email" column, "Google Chrome profiles".
- **Personal phone numbers:** host details / My device pages for phones, contact cards, Messages or call notifications, 2FA/SMS prompts, IdP user profiles. A presenter reported one after the 5.0.0 call. `sweep.py` flags `phone number?`, but OCR splits digits, so also check phone and IdP screens by eye.
- `/device/<token>` URLs, personal domains in URLs, and mobile serials OpenBlur didn't catch.
- Disk encryption recovery keys in the key modal, and meeting links with passcodes in calendar popups.
- Customer names on screen (blur them; cut them if spoken).

Fine to leave: public GitHub usernames, `@fleetdm.com` emails, private IPs, MACs on demo VMs, `localhost`, a contributor's email on a public GitHub profile.

## Optional polish (ask the owner)

Homebrew's ffmpeg has no `drawtext` filter (check with `ffmpeg -filters | grep drawtext`). Draw PNGs with PIL (Marker Felt for a handwritten look; draw ✓ as lines, since the font lacks the glyph) and add them to `overlays.txt`. Pop-in effect: three short scaled frames (60/85/105%). Done before:
- a struck-through misspoken version number, replaced by the correct one
- a periodic-table card for the release codename (Fleet names releases after elements)

Render a `-t 9` test and tile it before the full render.

## Known gotchas

- With ffmpeg 9.0.1, `ocr_pass.sh`'s frame `oNNNNN` is output second NNNNN+1, so `sweep.py`'s printed out/src times are 1 s early. Pad windows accordingly or fix the offset in `timemap.py`.
- `sweep.py`'s secret heuristic ignores all-caps tokens (Android zero-touch `EXTRA_ENROLLMENT_TOKEN` values). Check all-caps strings and QR codes by eye.
- Pad every blur window about 2 s on each side of the last sighting; 1 s leaked three spots on one first render.
- **A/V sync.** Zoom audio is 16 kHz AAC (64 ms frames), so a plain `aselect` drifts up to 64 ms per cut. `build_filter.py` cuts audio on the video frame grid to avoid that. If sync is still off, an audio-only fix needs no re-render: rebuild the audio and mux it with `-c:v copy`.
- **Scrolling pages and terminals leak between two boxes.** When a value moves, add a tall box over its whole column or pane for the seconds it is moving.
- The sweep's "harmless tmux tab" rule once hid a tunnel host ending in a digit (`demo2.ngrok.io`). The rule is fixed, but it's why step 6 greps for every blurred string.

## Red flags: STOP

- A render, frame, sheet, or OCR file written anywhere inside a git repo
- "I swept the contact sheets, it's clean" without an OCR sweep of the output
- Skimming the sweep's token list instead of reading it (a bare secret has no label next to it)
- Blur timestamps marked while the cut list is still changing
- Box coordinates from a downscaled grid, or one box for a window that moves
- `+faststart` in the encode, or `-filter_complex_script` (removed in ffmpeg 9; use `-/filter_complex FILE`)

## Quick reference

| Item | Value |
|---|---|
| Encode | `h264_videotoolbox -b:v 6M`, ~3x realtime with ~30 blurs (~25 min for 80 min) |
| OCR sweep | ~10 min extract + ~2 min OCR for 4.6k frames |
| Time mapping | `timemap.py W out2src N` / `src2out T` |
| Contact sheets | `tile.py FRAMEDIR OUTDIR STEP_SECONDS T0 COLS ROWS` |
| Owner prefs | Cut spoken customer names; blur (don't cut) on-screen info; open after "and scene"; keep presenter asides |
