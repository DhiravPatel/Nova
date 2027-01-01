#!/usr/bin/env python3
"""Generates the machine-readable catalogues from the specification.

  specgen.py                 write internal/catalog/data/*.json
  specgen.py slice FIL TRM   print the Alpha excerpt for modules (features,
                             connections, settings, events, life cycles, checks)
  specgen.py slice 1.0 CTR-05 CTR-08   the same for another stage, whole
                             modules or single features
"""
import json, pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
SPEC = ROOT / "NOVA Production Specification.md"
OUT = ROOT / "internal/catalog/data"
L = SPEC.read_text(encoding="utf-8").split("\n")

def find(prefix, start=0):
    for i in range(start, len(L)):
        if L[i].startswith(prefix):
            return i
    raise SystemExit(f"spec heading not found: {prefix}")

def block(prefix, stops, start=0):
    i = find(prefix, start)
    j = i + 1
    while j < len(L) and not L[j].startswith(stops):
        j += 1
    return L[i:j]

def cells(line):
    return [c.strip() for c in line.strip().strip("|").split("|")]

P5 = find("# Part 5")
FEATURE = re.compile(r"^#### ([A-Z]{3}-\d\d) (.+)$")

def feature_blocks():
    end, i = find("# Part 6"), P5
    while i < end:
        m = FEATURE.match(L[i])
        if not m:
            i += 1; continue
        j = i + 1
        while j < end and not re.match(r"^#{1,4} ", L[j]):
            j += 1
        yield m[1], m[2], L[i:j]
        i = j

def features():
    feats, errs = [], []
    for fid, title, b in feature_blocks():
        c = {}
        for ln in b:
            if ln.startswith("| ") and not ln.startswith("| Control"):
                k = cells(ln)
                if len(k) == 2: c[k[0]] = k[1]
        perms = re.findall(r"`([a-z.\-]+)`", c.get("Permission needed", ""))
        feats.append(dict(id=fid, title=title, module=fid[:3], release=c.get("Release", ""),
            permissions=perms, risk=c.get("Risk class", "").split(":")[0].strip(),
            confirmation=c.get("Confirmation", ""),
            fresh=c.get("Fresh identity check", "No").startswith("Yes"),
            by=c.get("Carried out by", ""), audit=c.get("Audit record", ""),
            phone=c.get("On a phone", ""), api=c.get("Through the interface for programs", "")))
        for n, ln in enumerate(b):
            m = re.match(r"^- \*\*(.+?)\*\* \(error ([A-Z]{3}-\d\d-E\d+)\)", ln)
            if m:
                says = nxt = ""
                for x in b[n+1:]:
                    if not x.startswith("  "): break  # the next error begins
                    if "The screen says:" in x: says = x.split("The screen says:",1)[1].strip().strip("“”")
                    if "What happens next:" in x: nxt = x.split("What happens next:",1)[1].strip()
                errs.append(dict(code=m[2], when=m[1].rstrip("."), says=says, next=nxt))
    return feats, errs

ROLES = ["Owner", "Administrator", "Developer", "Operator", "Viewer", "Guest"]

def permissions():
    out = []
    for ln in block("## 7.2", ("## ",)):
        if ln.startswith("| `"):
            k = cells(ln)
            out.append(dict(name=k[0].strip("`"), allows=k[1],
                roles=[r for r, v in zip(ROLES, k[2:8]) if v.lower().startswith("yes")], scope=k[8]))
    return out

def settings():
    out, mod = [], ""
    for ln in block("## 7.3", ("## ",)):
        m = re.match(r"^### .*\(([A-Z]{3})\)", ln)
        if m: mod = m[1]
        elif ln.startswith("| ") and not ln.startswith("| Setting"):
            k = cells(ln)
            slug = re.sub(r"[^a-z0-9]+", "-", k[0].lower()).strip("-")
            out.append(dict(key=f"{mod.lower()}.{slug}", module=mod, name=k[0], meaning=k[1], default=k[2], allowed=k[3]))
    return out

def events():
    out = []
    for ln in block("## 6.5", ("## ",)):
        m = re.match(r"^- `([a-z0-9.\-]+)`", ln)
        if m: out.append(dict(name=m[1], by="", carries="", listeners=[])); continue
        if not out: continue
        if "Announced by:" in ln: out[-1]["by"] = ", ".join(re.findall(r"\[([A-Z]{3}-\d\d)\]", ln))
        elif "Carries:" in ln: out[-1]["carries"] = ln.split("Carries:",1)[1].strip()
        elif "Modules that react:" in ln: out[-1]["listeners"] = re.findall(r"[A-Z]{3}", ln.split(":",1)[1])
    return out

def alert_rules():
    out = []
    for ln in block("## 7.5", ("## ",)):
        if ln.startswith("| ") and not ln.startswith("| Rule"):
            k = cells(ln)
            out.append(dict(id=re.sub(r"[^a-z0-9]+","-",k[0].lower()).strip("-"), name=k[0], module=k[1],
                condition=k[2], after=k[3], severity=k[4], first=k[5]))
    return out

def generate():
    OUT.mkdir(parents=True, exist_ok=True)
    f, e = features()
    data = dict(features=f, errors=e, permissions=permissions(), settings=settings(), events=events(), alertrules=alert_rules())
    for k, v in data.items():
        (OUT / f"{k}.json").write_text(json.dumps(v, ensure_ascii=False, indent=1) + "\n", encoding="utf-8")
        print(k, len(v))
    # Fails loudly if the parse no longer matches what the document promises.
    assert len(f) == 487 and len(data["permissions"]) == 161 and len(data["events"]) == 281, "counts differ from the specification"

def slice_(codes, stage="Alpha"):
    # A code may also be a single feature: "slice 1.0 CTR-05 CTR-08".
    only = {c for c in codes if "-" in c}
    codes = list(dict.fromkeys(c[:3] for c in codes))
    alpha = {x["id"] for x in features()[0] if x["release"] == stage and (not any(o[:3] == x["module"] for o in only) or x["id"] in only)}
    p6, p8 = find("# Part 6"), find("# Part 8")
    for c in codes:
        i = next(n for n in range(P5, p6) if re.match(rf"^## 5\.\d+ .*\({c}\)", L[n]))
        j = i + 1
        while not L[j].startswith("#### ") and not L[j].startswith("## "): j += 1
        print("\n".join(L[i:j]))
        for fid, _, b in feature_blocks():
            if fid in alpha and fid[:3] == c: print("\n".join(b))
        for start in (f"### Connections of",):
            n = next((n for n in range(p6, p8) if L[n].startswith(start) and L[n].endswith(f"({c})")), None)
            if n: print("\n".join(block(L[n], ("## ", "### "), n)))
        n = find("## 6.7")
        while n < p8:
            if L[n].startswith("### Life cycle"):
                b = block(L[n], ("## ", "### "), n)
                if any(f"({c})" in x for x in b[:4]): print("\n".join(b))
                n += len(b)
            else: n += 1
        print(f"\n### Settings of {c}")
        for s in settings():
            if s["module"] == c: print("-", s["key"], "|", s["meaning"], "| starts:", s["default"], "| allowed:", s["allowed"])
        for n in range(p8, len(L)):
            m = re.match(r"^#### Checks for ([A-Z]{3}-\d\d)", L[n])
            if m and m[1] in alpha and m[1][:3] == c: print("\n".join(block(L[n], ("# ", "## ", "### ", "#### "), n)))

if __name__ == "__main__":
    if sys.argv[1:2] == ["slice"]:
        a = sys.argv[2:]
        slice_(a[1:], a[0]) if a[0][0].isdigit() else slice_(a)
    else:
        generate()
