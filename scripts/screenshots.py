#!/usr/bin/env python3
"""Regenerates the screenshots in docs/images from poste itself.

Each scene runs `poste --demo` the way site/tools/capture.py does, in a
private tmux server with a throwaway HOME, and the captured screen is drawn
by a headless browser in the site's terminal font. Nothing is drawn by hand:
a picture shows what poste rendered.

    python3 scripts/screenshots.py            # all scenes
    python3 scripts/screenshots.py inbox      # some scenes

Needs what capture.py needs (tmux, Go, the Python wcwidth package) and
Chromium or Chrome. With ImageMagick installed the pictures are also reduced
to 256 colours, which makes them about a third of the size.
"""

import html
import importlib.util
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
FONTS = ROOT / "site" / "tools" / "fonts"
OUT = ROOT / "docs" / "images"

spec = importlib.util.spec_from_file_location("capture", ROOT / "site" / "tools" / "capture.py")
capture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(capture)

THEME = "poste"
# One cell is 9 by 20 CSS pixels: JetBrains Mono is 0.6em wide, and whole
# pixels keep the rows of a screen from drifting apart.
FONT, CELL_W, CELL_H = 15, 9, 20
PAD_X, PAD_Y = 22, 18
SCALE = 2

# name: (cols, rows, steps). Steps are capture.py's: keys to send, ("type",
# text) or ("wait", seconds). The mailbox list shows from 110 columns.
SCENES = {
    "inbox": (116, 30, [("wait", 0.4)]),
    "palette": (92, 24, ["C-k", ("wait", 0.4), ("type", "arch")]),
    "search": (116, 30, ["/", ("wait", 0.4), ("type", "weekend"), ("wait", 0.6)]),
    "compose": (92, 24, ["c", ("wait", 0.5), ("type", "mira@example.com"), "Tab", ("type", "Friday"), "Tab",
                         ("type", "Count me in. I'll bring the book."), ("wait", 0.4)]),
    "providers": (92, 24, ["C-a", ("wait", 0.4), "+", ("wait", 0.5)]),
    "conversation": (116, 30, [("wait", 0.6), "Enter", ("wait", 0.6), "t", ("wait", 0.8)]),
    "attachments": (116, 30, [("wait", 0.6), "Enter", ("wait", 0.4), "a", ("wait", 0.6), "j", "j", ("wait", 0.6)]),
}

PAGE = """<!doctype html><meta charset="utf-8">
<style>
@font-face {{ font-family: "JetBrains Mono"; font-weight: 400; src: url("{fonts}/JetBrainsMono-Regular.woff2") format("woff2"); }}
@font-face {{ font-family: "JetBrains Mono"; font-weight: 700; src: url("{fonts}/JetBrainsMono-Bold.woff2") format("woff2"); }}
@font-face {{ font-family: "JetBrains Mono"; font-style: italic; src: url("{fonts}/JetBrainsMono-Italic.woff2") format("woff2"); }}
html, body {{ margin: 0; background: transparent; }}
.term {{
  box-sizing: border-box; margin: 0; padding: {pad_y}px {pad_x}px; border-radius: 10px;
  width: {width}px; height: {height}px; overflow: hidden;
  font: {font}px/{cell_h}px "JetBrains Mono", monospace; letter-spacing: 0;
  white-space: pre; font-variant-ligatures: none; tab-size: 8;
  color: var(--term-fg); background: var(--term-bg);
}}
.term .c {{ display: inline-block; text-align: center; white-space: pre; position: relative; z-index: 1; }}
</style>
{block}
"""


def browser():
    for name in ("chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"):
        if path := shutil.which(name):
            return path
    sys.exit("needs Chromium or Chrome")


def trim(block):
    """Drops the empty rows above and below a screen: the frame's own padding
    stands in for them. (HTML would drop an empty first row of a <pre> anyway,
    leaving the picture one row taller than its text.)"""
    head, body = block.split(">", 1)
    rows = body.removesuffix("</pre>").split("\n")

    def empty(row):
        return not html.unescape(re.sub(r"<[^>]*>", "", row)).strip()

    while rows and empty(rows[-1]):
        rows.pop()
    while rows and empty(rows[0]):
        rows.pop(0)
    return head + ">" + "\n".join(rows) + "</pre>"


def shoot(chrome, work, name, block, cols):
    block = trim(block)
    lines = block.count("\n") + 1
    width, height = cols * CELL_W + 2 * PAD_X, lines * CELL_H + 2 * PAD_Y
    page = Path(work) / f"{name}.html"
    page.write_text(PAGE.format(fonts=FONTS.as_uri(), font=FONT, cell_h=CELL_H, pad_x=PAD_X, pad_y=PAD_Y,
                                width=width, height=height, block=block))
    png = OUT / f"{name}.png"
    subprocess.run([
        chrome, "--headless=new", "--disable-gpu", "--hide-scrollbars", f"--user-data-dir={work}/browser",
        f"--force-device-scale-factor={SCALE}", f"--window-size={width},{height}",
        "--default-background-color=00000000", f"--screenshot={png}", page.as_uri(),
    ], check=True, capture_output=True)
    if magick := shutil.which("magick"):
        subprocess.run([magick, str(png), "-dither", "None", "-colors", "256", "-strip",
                        "-define", "png:compression-level=9", f"PNG8:{png}"], check=True)
    print(f"wrote {png.relative_to(ROOT)} ({width * SCALE}x{height * SCALE}, {png.stat().st_size // 1024} KB)")


def main(names):
    unknown = [n for n in names if n not in SCENES]
    if unknown:
        sys.exit("unknown scenes: " + ", ".join(unknown))
    if not shutil.which("tmux"):
        sys.exit("needs tmux")
    chrome = browser()
    OUT.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as home:
        os.makedirs(f"{home}/cfg/poste")
        binary = f"{home}/poste"
        subprocess.run(["go", "build", "-o", binary, "."], cwd=ROOT, check=True)
        # A server whose panes keep 24-bit colour, separate from the user's.
        capture.tmux("kill-server", check=False)
        capture.tmux("-f", "/dev/null", "new-session", "-d", "-s", "keep")
        capture.tmux("set", "-g", "default-terminal", "tmux-256color")
        capture.tmux("set", "-as", "terminal-features", ",*:RGB")
        try:
            for name in names or SCENES:
                cols, rows, steps = SCENES[name]
                block = capture.capture(binary, home, name, THEME, cols, rows, name, steps)
                shoot(chrome, home, name, block, cols)
        finally:
            capture.tmux("kill-server", check=False)


if __name__ == "__main__":
    main(sys.argv[1:])
