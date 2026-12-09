# usage: tile.py <framedir> <outdir> <step_seconds> <t0> <cols> <rows>
import sys, os, glob, subprocess
from PIL import Image, ImageDraw, ImageFont
d, out, step, t0, cols, rows = sys.argv[1], os.path.abspath(sys.argv[2]), float(sys.argv[3]), float(sys.argv[4]), int(sys.argv[5]), int(sys.argv[6])
# Contact sheets show unredacted secrets; they must never sit where git can add them.
if subprocess.run(['git', '-C', os.path.dirname(out), 'rev-parse', '--is-inside-work-tree'], capture_output=True, text=True).stdout.strip() == 'true':
    sys.exit(f"{out} is inside a git repo; write sheets to the demos directory outside any repo")
os.makedirs(out, exist_ok=True)
files = sorted(glob.glob(os.path.join(d, '*.jpg')))
font = ImageFont.truetype('/System/Library/Fonts/Supplemental/Arial.ttf', 28)
n = cols*rows
for i in range(0, len(files), n):
    ims = [Image.open(f) for f in files[i:i+n]]
    w, h = ims[0].size
    sheet = Image.new('RGB', (w*cols, h*rows), 'black')
    for j, im in enumerate(ims):
        x, y = (j % cols)*w, (j//cols)*h
        sheet.paste(im, (x, y))
        t = t0 + (i+j)*step
        lab = f"{int(t//3600)}:{int(t%3600//60):02d}:{t%60:04.1f}"
        dr = ImageDraw.Draw(sheet)
        dr.rectangle([x, y, x+170, y+36], fill='yellow')
        dr.text((x+6, y+3), lab, fill='black', font=font)
    sheet.save(os.path.join(out, f"sheet{i//n:03d}.jpg"), quality=80)
