#!/usr/bin/env python3
"""Compare a candidate KiCad PCB with a gold one for the PCB design benchmark
(docs/work-board/pcb-design-benchmark-plan.md).

Ignores reference designators, net names and placement. Compares:
  parts   - multiset of (footprint, value)
  wiring  - Weisfeiler-Lehman hash of each part over the part/net graph
            (edges labelled by pad number), so equal wiring gives equal hashes
Usage: pcb_bench_check.py GOLD.kicad_pcb CANDIDATE.kicad_pcb   -> JSON, exit 0
if the wiring is identical, 1 otherwise.
"""
import hashlib
import json
import re
import sys
from collections import Counter

TOKEN = re.compile(r'"((?:[^"\\]|\\.)*)"|([()])|([^\s()"]+)')


def parse(text):
    stack, cur = [], []
    for m in TOKEN.finditer(text):
        if m.group(2) == "(":
            stack.append(cur)
            cur = []
        elif m.group(2) == ")":
            done, cur = cur, stack.pop()
            cur.append(done)
        else:
            cur.append(m.group(1) if m.group(1) is not None else m.group(3))
    return cur[0] if cur else []


def children(node, name):
    return [c for c in node if isinstance(c, list) and c and c[0] == name]


def load(path):
    """-> list of (label, {pad: net}) per footprint."""
    root = parse(open(path, encoding="utf-8").read())
    parts = []
    for fp in children(root, "footprint"):
        value = ""
        for p in children(fp, "property"):
            if len(p) > 2 and p[1] == "Value":
                value = p[2]
        pads = {}
        for pad in children(fp, "pad"):
            net = children(pad, "net")
            if net and len(net[0]) > 1 and net[0][1]:
                pads[pad[1]] = net[0][-1] if len(net[0]) == 2 else net[0][2]
        parts.append((f"{fp[1]}|{value}", pads))
    return parts


def h(*xs):
    return hashlib.sha1("\x1f".join(map(str, xs)).encode()).hexdigest()[:16]


def wl(parts, rounds=4):
    """Return sorted per-part hashes after WL refinement."""
    comp = [h("C", label) for label, _ in parts]
    nets = {}
    for i, (_, pads) in enumerate(parts):
        for pad, net in pads.items():
            nets.setdefault(net, []).append((i, pad))
    net_h = {n: h("N", len(m)) for n, m in nets.items()}
    for _ in range(rounds):
        new_net = {n: h("N", *sorted(f"{comp[i]}:{pad}" for i, pad in m))
                   for n, m in nets.items()}
        comp = [h(comp[i], *sorted(f"{pad}:{new_net[n]}" for pad, n in pads.items()))
                for i, (_, pads) in enumerate(parts)]
        net_h = new_net
    return comp, net_h


def compare(gold_path, cand_path):
    g, c = load(gold_path), load(cand_path)
    gp = Counter(label for label, _ in g)
    cp = Counter(label for label, _ in c)
    gh, gn = wl(g)
    ch, cn = wl(c)
    gc, cc = Counter(gh), Counter(ch)
    matched = sum((gc & cc).values())
    return {
        "gold_parts": len(g), "cand_parts": len(c),
        "missing_parts": sorted((gp - cp).elements()),
        "extra_parts": sorted((cp - gp).elements()),
        "gold_nets": len(gn), "cand_nets": len(cn),
        "parts_wired_like_gold": matched,
        "wiring_score": round(matched / max(len(g), 1), 3),
        "identical": gc == cc and gp == cp,
    }


if __name__ == "__main__":
    if len(sys.argv) != 3:
        sys.exit(__doc__)
    res = compare(sys.argv[1], sys.argv[2])
    print(json.dumps(res, indent=2))
    sys.exit(0 if res["identical"] else 1)
