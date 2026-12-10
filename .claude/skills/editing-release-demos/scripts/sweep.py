#!/usr/bin/env python3
"""Scan OCR of the rendered output for anything that still looks sensitive.

usage: python3 sweep.py WORKDIR OCR.tsv
OCR.tsv comes from ocr_pass.sh, which OCRs 1fps frames named o00000.jpg... (frame number == output second).
Prints clusters (same place on screen, consecutive seconds) with output time, SOURCE time,
and the pixel box, so each hit can go straight into blurs.txt.
Pad every box ~15px and every window ~2s (1fps sampling); OCR boxes hug the text.
"Done" = the pattern section prints CLEAN and every token line has a written verdict
(blurred, or harmless with a reason) in EDIT-DECISIONS.md.
Every cluster still needs a human look: some hits are harmless (tmux tab names, GitHub
usernames, docs field names), but anything holding a value gets blurred.
"""
import re, sys
W, T = sys.argv[1], sys.argv[2]
cuts = sorted(tuple(map(float, l.split()[:2])) for l in open(f'{W}/cuts.txt') if l.strip() and not l.startswith('#'))
def o2s(o):
    t = o
    for a, b in cuts:
        if t >= a: t += b - a
    return t

PATTERNS = {
    'tunnel URL': r'ngrok\.|\.ngrok|trycloudflare|loca\.lt',
    'token/cookie': r'bearer\s+\S{12,}|authorization:|sails\.sid|host-token|session=|api[_-]?key|token=',
    'enroll secret value': r'enrollsecret\s+\S{10,}|"enroll_secret"\s*:\s*"\S',
    'device token URL': r'/device/[0-9a-f]{6,}',
    'IP in logs/JSON': r'ip_addr|x_for_ip|public_ip|remote_addr',
    'personal email': r'[a-z0-9._%+-]+@(gmail|yahoo|hotmail|outlook|icloud|proton)\.',
    'phone number?': r'\+\d[\d\s().-]{8,16}\d\b|\(?\b\d{3}\)?[\s.-]\d{3}[\s.-]\d{4}\b',  # +intl, or NANP with separators; expect false positives, read them
    'IPv6': r'\b[0-9a-f]{4}:[0-9a-f]{1,4}:[0-9a-f]{1,4}:[0-9a-f]{1,4}:',
}
IP = re.compile(r'\b(\d{1,3}(?:\.\d{1,3}){3})\b')
PRIVATE = re.compile(r'^(10\.|192\.168\.|127\.|0\.|172\.(1[6-9]|2\d|3[01])\.|169\.254\.)')
HARMLESS = re.compile(r'(?<![\w.-])\d\s*[:.]\s*ngrok\b|ngrok\s*-\s*Insp', re.I)  # tmux "1:ngrok" tab, "ngrok - Inspect" tab title (lookbehind: a host like demo2.ngrok.io is NOT harmless)

TOKEN = re.compile(r'[A-Za-z0-9_+/=-]{24,}')
def secretish(tok):  # mixed-case + digits, not a URL path/UUID/branch name
    return (re.search(r'[a-z]', tok) and re.search(r'[A-Z]', tok) and re.search(r'\d', tok)
            and tok.count('/') < 2 and tok.count('-') < 3)
tokens = {}  # prefix -> [first_sec, last_sec, x, y, example]

hits = []
for line in open(T, encoding='utf-8', errors='replace'):
    p = line.rstrip('\n').split('\t', 5)
    if len(p) < 6 or not p[0][1:6].isdigit(): continue
    sec, (x, y, w, h), txt = int(p[0][1:6]), map(int, p[1:5]), p[5]
    kinds = [k for k, rx in PATTERNS.items() if re.search(rx, txt, re.I)]
    for tok in TOKEN.findall(txt):
        if secretish(tok):
            e = tokens.setdefault(tok[:10], [sec, sec, x, y, w, h, tok])
            e[0], e[1] = min(e[0], sec), max(e[1], sec)
    for ip in IP.findall(txt):
        parts = list(map(int, ip.split('.')))
        if max(parts) <= 255 and not PRIVATE.match(ip) and parts[0] > 1:  # skip private + version-like 1.x.y.z
            kinds.append('public IPv4?')
    if kinds and not (HARMLESS.search(txt) and kinds == ['tunnel URL']):
        hits.append((sec, x, y, w, h, '/'.join(kinds), txt[:80]))

clusters = []
for s, x, y, w, h, k, t in sorted(hits):
    for c in clusters:
        if c['k'] == k and abs(c['y'] - y) < 40 and abs(c['x'] - x) < 300 and s - c['t1'] <= 6:
            c.update(t1=s, x0=min(c['x0'], x), x1=max(c['x1'], x + w), y0=min(c['y0'], y), y1=max(c['y1'], y + h), n=c['n'] + 1)
            break
    else:
        clusters.append(dict(k=k, t0=s, t1=s, x=x, y=y, x0=x, x1=x + w, y0=y, y1=y + h, n=1, txt=t))
for c in clusters:
    print(f"[{c['k']}] out {c['t0']//60}:{c['t0']%60:02d}-{c['t1']//60}:{c['t1']%60:02d}  "
          f"src {o2s(c['t0']):.0f}-{o2s(c['t1']):.0f}  box x{c['x0']}-{c['x1']} y{c['y0']}-{c['y1']}  n={c['n']} | {c['txt']}")
print(f"{len(clusters)} pattern clusters" if clusters else "CLEAN: no sensitive patterns found")
print(f"\n== {len(tokens)} unique long mixed-case tokens (secrets? server instance/trace IDs are usually fine):")
for pre, (a, b, x, y, w, h, tok) in sorted(tokens.items(), key=lambda kv: kv[1][0]):
    print(f"  out {a//60}:{a%60:02d}-{b//60}:{b%60:02d}  src {o2s(a):.0f}-{o2s(b):.0f}  line box x{x}-{x+w} y{y}-{y+h} | {tok[:48]}")
