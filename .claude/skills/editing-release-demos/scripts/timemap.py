#!/usr/bin/env python3
"""Map between source and output time using WORKDIR/cuts.txt.

  python3 timemap.py W out2src 2863 2897      # output seconds -> source seconds
  python3 timemap.py W src2out 3324.8         # source seconds -> output seconds
  python3 timemap.py W blurs                  # blurs.txt windows in output time (for EDIT-DECISIONS / owner spot-checks)
  python3 timemap.py W seams                  # output time of every cut seam
"""
import sys
W, mode, args = sys.argv[1], sys.argv[2], sys.argv[3:]
cuts = sorted(tuple(map(float, l.split()[:2])) for l in open(f'{W}/cuts.txt') if l.strip() and not l.startswith('#'))

def s2o(t):
    r = 0
    for a, b in cuts:
        if t >= b: r += b - a
        elif t > a: return a - r  # inside a cut -> its seam
    return t - r

def o2s(o):
    t = o
    for a, b in cuts:
        if t >= a: t += b - a
    return t

def fmt(t): return f"{int(t//3600)}:{int(t%3600//60):02d}:{t%60:04.1f}"

if mode == 'out2src':
    for x in args: print(x, round(o2s(float(x)), 2))
elif mode == 'src2out':
    for x in args: print(x, round(s2o(float(x)), 2), fmt(s2o(float(x))))
elif mode == 'blurs':
    for l in open(f'{W}/blurs.txt'):
        if l.startswith('#') or not l.strip(): continue
        p = l.split(); ws = [tuple(map(float, s.split('-'))) for s in p[5].split(',')]
        print(p[0], ', '.join(f"{fmt(s2o(a))}–{fmt(s2o(b))}" for a, b in ws), '|', ' '.join(p[6:]))
elif mode == 'seams':
    for a, b in cuts: print(f"src {a:.2f}-{b:.2f}  seam at out {fmt(s2o(a))}")
