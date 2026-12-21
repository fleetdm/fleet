#!/usr/bin/env python3
"""Build the ffmpeg filter graph for one render pass.

usage: python3 build_filter.py WORKDIR
Reads (all times are SOURCE seconds):
  WORKDIR/cuts.txt      "start end reason..."            one cut per line; last cut's end >= source duration trims the tail
  WORKDIR/blurs.txt     "ID x y w h a-b[,c-d...] reason"  '#' lines ignored
  WORKDIR/overlays.txt  "file.png x y start end"         optional; PNGs resolved relative to WORKDIR
Writes WORKDIR/filter.txt and WORKDIR/inputs.txt (extra -i args for overlay PNGs).
Render (absolute paths: a relative output lands in whatever repo the session runs from):
  ffmpeg -i SRC.mp4 $(cat W/inputs.txt) -/filter_complex W/filter.txt -map '[vout]' -map '[aout]' \
    -c:v h264_videotoolbox -b:v 6M -pix_fmt yuv420p -c:a aac -b:a 96k W/render-tmp.mp4
Mid-video test: add `-t <output seconds>` (it decodes from the start, so timing expressions stay valid).
Never test with -ss: it resets t and every enable/select window shifts.
(ffmpeg 9 removed -filter_complex_script; `-/filter_complex FILE` is the replacement.)
"""
import os, subprocess, sys

W = os.path.abspath(sys.argv[1])
# Recordings and work files hold unredacted secrets and are huge; they must never sit where git can add them.
if subprocess.run(['git', '-C', W, 'rev-parse', '--is-inside-work-tree'], capture_output=True, text=True).stdout.strip() == 'true':
    sys.exit(f"{W} is inside a git repo; use a work dir in the demos directory outside any repo")
def lines(name):
    p = os.path.join(W, name)
    if not os.path.exists(p): return []
    return [l.split() for l in open(p) if l.strip() and not l.startswith('#')]

blurs = []
for p in lines('blurs.txt'):
    x, y, w, h = (int(v) // 2 * 2 for v in p[1:5])  # even dims for yuv420p
    if min(w, h) < 16: sys.exit(f"{p[0]}: box {w}x{h} too small to blur; pad it to >=16px")
    wins = [tuple(map(float, s.split('-'))) for s in p[5].split(',')]
    blurs.append((x, y, w, h, wins))
cuts = [tuple(map(float, p[:2])) for p in lines('cuts.txt')]
ovs = lines('overlays.txt')

f = [f"[0:v]split={len(blurs)+1}[v0]" + ''.join(f"[c{i}]" for i in range(len(blurs)))]
prev = 'v0'
for i, (x, y, w, h, wins) in enumerate(blurs):
    m = min(w, h); lr = min(20, m // 2 - 1); cr = min(10, m // 4 - 1)  # boxblur radius must fit the box
    en = '+'.join(f"between(t,{a},{b})" for a, b in wins)
    f.append(f"[c{i}]crop={w}:{h}:{x}:{y},boxblur=luma_radius={lr}:luma_power=2:chroma_radius={cr}:chroma_power=2[b{i}]")
    f.append(f"[{prev}][b{i}]overlay={x}:{y}:enable='{en}'[o{i}]"); prev = f"o{i}"
for j, (png, ox, oy, a, b) in enumerate(ovs):
    f.append(f"[{j+1}:v]format=rgba[p{j}]")
    f.append(f"[{prev}][p{j}]overlay={ox}:{oy}:shortest=1:enable='between(t,{a},{b})'[q{j}]"); prev = f"q{j}"
sel = '+'.join(f"between(t,{a},{b})" for a, b in cuts)
f.append(f"[{prev}]select='not({sel})',setpts=N/FRAME_RATE/TB[vout]")
# Audio: cut on the SAME frame grid the video select uses, with 1 ms audio frames.
# (Zoom audio is 16 kHz AAC = 64 ms frames; a plain aselect drifts up to 64 ms per cut -> 0.2 s lip-sync error.)
# Video frame k has t=(k+1)/FPS (Zoom's first frame is at 1/FPS); a frame is dropped when a <= t <= b.
FPS = 25
asegs = []
for a, b in cuts:
    k0 = max(int(a * FPS) - 2, 0)
    while (k0 + 1) * (1 / FPS) < a: k0 += 1
    k1 = int(b * FPS) + 1
    while (k1 + 1) * (1 / FPS) > b: k1 -= 1
    if k1 < k0: continue
    asegs.append((0.0 if k0 == 0 else (k0 + 1) / FPS, (k1 + 2) / FPS))
asel = '+'.join(f"between(t,{A:.4f},{B - 0.0006:.4f})" for A, B in asegs)
f.append(f"[0:a]asetnsamples=n=16:p=0,aselect='not({asel})',asetpts=N/SR/TB[aout]")
open(os.path.join(W, 'filter.txt'), 'w').write(';\n'.join(f))
open(os.path.join(W, 'inputs.txt'), 'w').write(' '.join(
    f"-loop 1 -framerate 25 -i {os.path.join(W, o[0])}" for o in ovs))
print(f"{len(blurs)} blurs, {len(ovs)} overlays, {len(cuts)} cuts")
