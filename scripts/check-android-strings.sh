#!/usr/bin/env bash
# Checks Android string resources:
#  - values/ and values-ru/ define the same <string>/<plurals> keys
#    (strings marked translatable="false" live only in values/)
#  - format placeholders (%1$s, %d, ...) match between locales
#  - no unescaped apostrophes / stray quotes that aapt2 would reject
#  - every R.string.* / R.plurals.* referenced from Kotlin exists in both locales
# Usage: scripts/check-android-strings.sh   (exit 1 on any problem)
set -euo pipefail
cd "$(dirname "$0")/.."
exec python3 - <<'PY'
import re, sys, pathlib
import xml.etree.ElementTree as ET

res = pathlib.Path("android/app/src/main/res")
src = pathlib.Path("android/app/src/main/java")
EN, RU = res / "values", res / "values-ru"
FMT = re.compile(r"%(?:\d+\$)?[-#+ 0,(]*\d*(?:\.\d+)?[sdfxXc]")
errors = []


def load_dir(directory, label):
    strings, plurals, untranslatable = {}, {}, set()
    files = sorted(directory.glob("*.xml")) if directory.is_dir() else []
    if not files:
        errors.append(f"{label}: no XML resources under {directory}")
    for path in files:
        root = ET.parse(path).getroot()
        for el in root:
            name = el.get("name")
            if name is None:
                continue
            if el.tag == "string":
                if name in strings:
                    errors.append(f"{label}:{path.name}: duplicate string {name}")
                if el.get("translatable") == "false":
                    untranslatable.add(name)
                strings[name] = "".join(el.itertext())
            elif el.tag == "plurals":
                if name in plurals:
                    errors.append(f"{label}:{path.name}: duplicate plurals {name}")
                plurals[name] = {i.get("quantity"): "".join(i.itertext()) for i in el.findall("item")}
    return strings, plurals, untranslatable

def check_text(locale, key, text):
    t = text.strip()
    if re.search(r"(?<!\\)'", t) and not (t.startswith('"') and t.endswith('"')):
        errors.append(f"{locale}:{key}: unescaped apostrophe")
    if re.search(r'(?<!\\)"', t) and not (t.startswith('"') and t.endswith('"')):
        errors.append(f"{locale}:{key}: unescaped double quote")
    if t[:1] in ("@", "?"):
        errors.append(f"{locale}:{key}: leading {t[0]} must be escaped")

en_s, en_p, en_untr = load_dir(EN, "en")
ru_s, ru_p, ru_untr = load_dir(RU, "ru")

en_keys = set(en_s) - en_untr
for k in sorted(en_keys - set(ru_s)):
    errors.append(f"ru: missing <string name=\"{k}\">")
for k in sorted(set(ru_s) - set(en_s)):
    errors.append(f"ru: extra <string name=\"{k}\"> not in values/")
for k in sorted(en_untr & set(ru_s)):
    errors.append(f"ru: {k} is translatable=\"false\" and must not be translated")
for k in sorted(set(en_p) ^ set(ru_p)):
    errors.append(f"plurals key mismatch: {k}")

for k in sorted(en_keys & set(ru_s)):
    if sorted(FMT.findall(en_s[k])) != sorted(FMT.findall(ru_s[k])):
        errors.append(f"{k}: placeholder mismatch en={FMT.findall(en_s[k])} ru={FMT.findall(ru_s[k])}")
for loc, ss in (("en", en_s), ("ru", ru_s)):
    for k, v in ss.items():
        check_text(loc, k, v)
for k in sorted(set(en_p) & set(ru_p)):
    if "other" not in en_p[k] or "other" not in ru_p[k]:
        errors.append(f"plurals {k}: missing 'other'")
    for q in ("one", "few", "many", "other"):
        if q not in ru_p[k]:
            errors.append(f"plurals {k}: ru missing quantity '{q}'")
    fmts = {tuple(sorted(FMT.findall(v))) for v in list(en_p[k].values()) + list(ru_p[k].values())}
    if len(fmts) > 1:
        errors.append(f"plurals {k}: placeholder mismatch across quantities {fmts}")
    for loc, items in (("en", en_p[k]), ("ru", ru_p[k])):
        for q, v in items.items():
            check_text(loc, f"{k}[{q}]", v)

refs = set()
for f in src.rglob("*.kt"):
    for kind, name in re.findall(r"\bR\.(string|plurals)\.([A-Za-z0-9_]+)", f.read_text(encoding="utf-8")):
        refs.add((kind, name, str(f)))
for kind, name, f in sorted(refs):
    if kind == "string":
        if name not in en_s:
            errors.append(f"{f}: R.string.{name} missing in values/")
        elif name not in en_untr and name not in ru_s:
            errors.append(f"{f}: R.string.{name} missing in values-ru/")
    else:
        if name not in en_p or name not in ru_p:
            errors.append(f"{f}: R.plurals.{name} missing in a locale")

used = {n for _, n, _ in refs}
unused = sorted((set(en_s) | set(en_p)) - used)
print(f"strings: {len(en_s)} en / {len(ru_s)} ru, plurals: {len(en_p)}, Kotlin refs: {len(used)}, "
      f"defined-but-unreferenced: {len(unused)}")
if errors:
    print("\n".join("FAIL " + e for e in errors))
    sys.exit(1)
print("OK: values/ and values-ru/ are consistent")
PY
