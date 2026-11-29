#!/usr/bin/env python3
"""Builds the site's web fonts and the @font-face rules that load them.

Each face in site/tools/fonts is split in two with unicode-range. The core
file holds Latin text, punctuation and the symbol blocks terminal screens are
drawn with: everything the site and poste's demo show, so a page needs only
it. The rest file holds every other character in the font, and a browser
downloads it only for a page that uses one of them.

The fonts go to site/fonts and the rules between the fonts markers in
site/style.css. The fonts are not committed: run this once before serving
site/ locally. The Pages workflow runs it on every deploy.

Needs fontTools and brotli: pip install fonttools brotli
"""

import io
import re
from pathlib import Path

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib import instancer

SITE = Path(__file__).resolve().parent.parent
SOURCES = SITE / "tools" / "fonts"
OUT = SITE / "fonts"
CSS = SITE / "style.css"
START = "/* fonts: written by tools/fonts.py */"
END = "/* fonts end */"

LATIN = [(0x20, 0x7E), (0xA0, 0xFF), (0x131, 0x131), (0x152, 0x153), (0x2C6, 0x2C6), (0x2DA, 0x2DA),
         (0x2DC, 0x2DC), (0x2000, 0x206F), (0x20AC, 0x20AC), (0x2122, 0x2122), (0xFFFD, 0xFFFD)]
# Box drawing and blocks, then the other symbols the site's screens and poste
# draw. A symbol left out still renders, from the rest file.
TERMINAL = [(0x2500, 0x259F)] + [(ord(c), ord(c)) for c in "←↑→↓↗↳↶↻⇧≡⌫▣▤▸▾◂○●★☆⚠✓✗"]
# The site turns ligatures off, so their tables and glyphs are left out.
MONO_FEATURES = ["ccmp", "kern", "locl", "mark", "mkmk"]

# family, source file, weight, style, core ranges, layout features (None
# keeps all), axis limits. Geist keeps only the weights the site uses.
FACES = [
    ("Geist", "Geist-Variable", "400 700", "normal", LATIN + [(0x2190, 0x2199)], None, {"wght": (400, 700)}),
    ("JetBrains Mono", "JetBrainsMono-Regular", "400", "normal", LATIN + TERMINAL, MONO_FEATURES, None),
    ("JetBrains Mono", "JetBrainsMono-Bold", "700", "normal", LATIN + TERMINAL, MONO_FEATURES, None),
    ("JetBrains Mono", "JetBrainsMono-Italic", "400", "italic", LATIN + TERMINAL, MONO_FEATURES, None),
]


def expand(ranges):
    return {cp for lo, hi in ranges for cp in range(lo, hi + 1)}


def unicode_range(cps):
    """CSS unicode-range listing exactly cps. A range is never stretched over
    code points the font lacks: a page showing one would fetch the file for a
    glyph it does not have."""
    out = []
    for cp in sorted(cps):
        if out and out[-1][1] == cp - 1:
            out[-1][1] = cp
        else:
            out.append([cp, cp])
    return ", ".join(f"U+{lo:X}" if lo == hi else f"U+{lo:X}-{hi:X}" for lo, hi in out)


def load(source, axes):
    font = TTFont(source)
    if not axes:
        return font
    # Saved and read back: the subsetter cannot read the instancer's lazily
    # loaded variation data.
    data = io.BytesIO()
    instancer.instantiateVariableFont(font, axes).save(data)
    return TTFont(io.BytesIO(data.getvalue()))


def subset_woff2(font, cps, features):
    options = subset.Options()
    options.flavor = "woff2"
    options.layout_features = features or ["*"]
    options.name_IDs = ["*"]
    options.notdef_outline = True
    options.ignore_missing_unicodes = True
    subsetter = subset.Subsetter(options)
    subsetter.populate(unicodes=cps)
    subsetter.subset(font)
    font.flavor = "woff2"
    data = io.BytesIO()
    font.save(data)
    return data.getvalue()


def main():
    OUT.mkdir(exist_ok=True)
    rules = [START]
    for family, name, weight, style, core_ranges, features, axes in FACES:
        source = SOURCES / f"{name}.woff2"
        covered = set(TTFont(source).getBestCmap())
        core = expand(core_ranges) & covered
        rest = covered - core
        for part, cps in (("core", core), ("rest", rest)):
            data = subset_woff2(load(source, axes), cps, features)
            (OUT / f"{name}-{part}.woff2").write_bytes(data)
            rules.append(
                f'@font-face {{ font-family: "{family}"; src: url("fonts/{name}-{part}.woff2") format("woff2"); '
                f"font-weight: {weight}; font-style: {style}; font-display: swap; unicode-range: {unicode_range(cps)}; }}"
            )
            print(f"{name}-{part}.woff2: {len(cps)} characters, {len(data) / 1024:.1f} KB")
    rules.append(END)
    css = CSS.read_text()
    block = re.compile(re.escape(START) + r".*?" + re.escape(END), re.S)
    if not block.search(css):
        raise SystemExit(f"fonts.py: {CSS} has no {START} ... {END} block")
    CSS.write_text(block.sub(lambda _: "\n".join(rules), css, count=1))


if __name__ == "__main__":
    main()
