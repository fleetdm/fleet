#!/bin/bash
# One verification pass: extract the rendered output at 1fps (full res) and OCR every frame.
# usage: bash ocr_pass.sh RENDER.mp4 W     -> W/frames/o00000.jpg... and W/ocr.tsv
# Frame oNNNNN.jpg == output second NNNNN (-start_number 0). ~10 min extract + ~2 min OCR for 75 min.
set -euo pipefail
R=$1; W=$(cd "$2" && pwd); HERE=$(cd "$(dirname "$0")" && pwd)
# Frames show unredacted secrets; they must never sit where git can add them.
if [ "$(git -C "$W" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then
  echo "$W is inside a git repo; use a work dir in the demos directory outside any repo" >&2; exit 1
fi
[ -x "$W/ocr" ] || swiftc -O "$HERE/ocr.swift" -o "$W/ocr"
rm -rf "$W/frames" "$W"/part_*.tsv; mkdir -p "$W/frames"
ffmpeg -v error -hwaccel videotoolbox -i "$R" -an -vf "fps=1:round=down" -q:v 2 -start_number 0 "$W/frames/o%05d.jpg"
cd "$W/frames"
# one output file per worker: shared stdout interleaves lines from parallel workers
ls o*.jpg | xargs -P 12 -n 40 sh -c "\"$W/ocr\" \"\$@\" > \"$W/part_\$\$.tsv\"" _
cat "$W"/part_*.tsv > "$W/ocr.tsv"; rm "$W"/part_*.tsv
echo "$(ls | wc -l | tr -d ' ') frames, $(wc -l < "$W/ocr.tsv" | tr -d ' ') OCR lines -> $W/ocr.tsv"
