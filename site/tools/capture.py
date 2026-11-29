#!/usr/bin/env python3
"""Regenerates the terminal screens on the landing page from poste itself.

Each scene runs `poste --demo` in a private tmux server, presses keys, and
captures the pane with its colours. The capture becomes HTML spans, written
into site/index.html between <!-- capture:NAME --> and <!-- /capture:NAME -->.
Nothing is drawn by hand: what the page shows is what poste rendered.

    python3 site/tools/capture.py            # all scenes
    python3 site/tools/capture.py inbox      # some scenes

Needs tmux, Go, and the Python wcwidth package. Uses a throwaway HOME, so no real account is touched.
"""

import html
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

import wcwidth

ROOT = Path(__file__).resolve().parents[2]
INDEX = ROOT / "site" / "index.html"
SOCKET = "poste-site-capture"

# Each theme's background and text colours, as poste paints them. Cells
# without colours of their own show the terminal's, which match these in a
# terminal set up for the theme.
THEMES = {name: (bg, fg) for name, bg, fg in re.findall(
    r'\{"([a-z-]+)", "[^"]+", \[13\]string\{"(#[0-9A-Fa-f]{6})", "(#[0-9A-Fa-f]{6})"',
    (ROOT / "internal/ui/themes.go").read_text())}

# The site's screens are shown in this theme; style.css and site/try match it.
SITE = "catppuccin-mocha"

# name: (theme, cols, rows, alt text, steps). A step is keys to send ("Enter",
# "C-k"), ("type", text), or ("wait", seconds). Scenes shown side by side on
# the page are captured narrow, so their text stays readable when scaled down.
DOWN4 = ["Down", "Down", "Down", "Down", ("wait", 0.5)]
SCENES = {
    "inbox": (SITE, 116, 28, "poste's three panes: mailboxes, the message list, and an open email from Mira Chen", []),
    "setup": (SITE, 72, 31, "The Gmail sign-in form, asking for an email address and an app password, with the steps to create one",
              ["C-a", ("wait", 0.4), "+", ("wait", 0.3), "Enter", ("wait", 0.6)]),
    "receipt": (SITE, 80, 24, "An HTML receipt in the reader, with its table intact and its link listed as [1]",
                ["Down"] * 7 + [("wait", 0.5)]),
    "thread": (SITE, 76, 25, "A three-message conversation, with the replies drawn as a tree", ["t", ("wait", 0.6)]),
    "attach": (SITE, 76, 25, "Attachment list beside the email, previewing a text file",
               ["a", ("wait", 0.6), "Down", "Down"]),
    "undo": (SITE, 84, 22, "An email just archived, with a notice offering z to undo",
             ["Down", "Down", "Down", "e", ("wait", 0.6)]),
    "palette": (SITE, 76, 22, "The command palette filtered by \"arch\", with Archive first and its shortcut e",
                ["C-k", ("wait", 0.4), ("type", "arch")]),
    "search": (SITE, 76, 22, "Mailbox search for \"weekend\", showing two cached matches while it searches",
               ["/", ("wait", 0.4), ("type", "weekend")]),
    "compose": (SITE, 80, 24, "The reply composer, with From, To and Subject filled in and a short reply typed",
                ["r", ("wait", 0.8), ("type", "Saturday works. I'll bring coffee and the trail map.")]),
    "settings": (SITE, 72, 22, "Reading settings: image rendering off, remote images set to ask",
                 [",", ("wait", 0.4), "Down", "Down", "Enter", ("wait", 0.4)]),
    "theme-catppuccin-mocha": ("catppuccin-mocha", 116, 25, "poste in the Catppuccin Mocha theme", DOWN4),
    "theme-poste": ("poste", 116, 25, "poste in its own theme", DOWN4),
    "theme-tokyo-night": ("tokyo-night", 116, 25, "poste in the Tokyo Night theme", DOWN4),
    "theme-gruvbox-dark": ("gruvbox-dark", 116, 25, "poste in the Gruvbox Dark theme", DOWN4),
    "theme-solarized-light": ("solarized-light", 116, 25, "poste in the Solarized Light theme", DOWN4),
}

SGR = re.compile(r"\x1b\[([0-9;:]*)m")
OSC = re.compile(r"\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)")
BASIC = ["#000000", "#cd3131", "#0dbc79", "#e5e510", "#2472c8", "#bc3fbc", "#11a8cd", "#e5e5e5",
         "#666666", "#f14c4c", "#23d18b", "#f5f543", "#3b8eea", "#d670d6", "#29b8db", "#ffffff"]


def xterm256(n):
    if n < 16:
        return BASIC[n]
    if n < 232:
        n -= 16
        steps = [0, 95, 135, 175, 215, 255]
        return "#%02x%02x%02x" % (steps[n // 36], steps[n // 6 % 6], steps[n % 6])
    v = 8 + (n - 232) * 10
    return "#%02x%02x%02x" % (v, v, v)


def colour(params, i):
    """Reads a 38/48 colour starting at params[i]; returns (colour, next index)."""
    if i + 1 < len(params) and params[i + 1] == 2 and i + 4 < len(params):
        return "#%02x%02x%02x" % tuple(params[i + 2:i + 5]), i + 5
    if i + 1 < len(params) and params[i + 1] == 5 and i + 2 < len(params):
        return xterm256(params[i + 2]), i + 3
    return None, i + 1


def cells(text):
    """Escapes text, holding each run of non-ASCII characters to the cells
    the terminal gave it. Glyphs missing from the page's font (▣, ★, ↳,
    Devanagari) fall back to fonts of other widths and would otherwise push
    the rest of the row out of its columns."""
    out = []
    for run in re.split(r"([^\x00-\x7f]+)", text):
        if run and ord(run[0]) > 0x7f:
            width = max(wcwidth.wcswidth(run), 0)
            out.append('<span class="c" style="width:%dch">%s</span>' % (width, html.escape(run, quote=False)))
        else:
            out.append(html.escape(run, quote=False))
    return "".join(out)


def to_html(screen):
    """Converts SGR-coloured text, one terminal row per line, to spans."""
    screen = OSC.sub("", screen)
    state = {"fg": None, "bg": None, "b": False, "d": False, "i": False, "u": False, "r": False}
    out = []
    for line in screen.rstrip("\n").split("\n"):
        pos = 0
        row = []
        for m in list(SGR.finditer(line)) + [None]:
            end = m.start() if m else len(line)
            text = line[pos:end]
            if text:
                fg, bg = state["fg"], state["bg"]
                if state["r"]:
                    fg, bg = bg or "var(--term-bg)", fg or "var(--term-fg)"
                style = []
                if fg:
                    style.append("color:" + fg)
                if bg:
                    style.append("background:" + bg)
                if state["b"]:
                    style.append("font-weight:700")
                if state["d"]:
                    style.append("opacity:.6")
                if state["i"]:
                    style.append("font-style:italic")
                if state["u"]:
                    style.append("text-decoration:underline")
                body = cells(text)
                row.append('<span style="%s">%s</span>' % (";".join(style), body) if style else body)
            if not m:
                break
            pos = m.end()
            params = [int(p) if p else 0 for p in m.group(1).replace(":", ";").split(";")] or [0]
            i = 0
            while i < len(params):
                p = params[i]
                if p == 0:
                    state = dict.fromkeys(state, None) | {"b": False, "d": False, "i": False, "u": False, "r": False}
                elif p == 1:
                    state["b"] = True
                elif p == 2:
                    state["d"] = True
                elif p == 3:
                    state["i"] = True
                elif p == 4:
                    state["u"] = True
                elif p == 7:
                    state["r"] = True
                elif p == 22:
                    state["b"] = state["d"] = False
                elif p == 23:
                    state["i"] = False
                elif p == 24:
                    state["u"] = False
                elif p == 27:
                    state["r"] = False
                elif 30 <= p <= 37 or 90 <= p <= 97:
                    state["fg"] = BASIC[p - 30 if p < 90 else p - 82]
                elif 40 <= p <= 47 or 100 <= p <= 107:
                    state["bg"] = BASIC[p - 40 if p < 100 else p - 92]
                elif p == 39:
                    state["fg"] = None
                elif p == 49:
                    state["bg"] = None
                elif p in (38, 48):
                    c, i = colour(params, i)
                    state["fg" if p == 38 else "bg"] = c
                    continue
                i += 1
        out.append("".join(row))
    return "\n".join(out)


def tmux(*args, check=True):
    return subprocess.run(["tmux", "-L", SOCKET, *args], check=check, capture_output=True, text=True).stdout


def capture(binary, home, name, theme, cols, rows, alt, steps):
    command = " ".join([
        "env", "-u", "NO_COLOR", "-u", "CLICOLOR", "-u", "CLICOLOR_FORCE",
        "TERM=xterm-256color", "COLORTERM=truecolor", "TZ=UTC", "LANG=C.UTF-8",
        # The demo runs no other programs. An empty PATH also hides Voxtype,
        # so a typed space is a space rather than hold-to-dictate.
        f"PATH={home}/empty",
        f"HOME={home}", f"XDG_CONFIG_HOME={home}/cfg", f"XDG_CACHE_HOME={home}/cache", "POSTE_NO_IMAGES=1",
        binary, "--demo", "--theme", theme,
    ])
    tmux("new-session", "-d", "-s", name, "-x", str(cols), "-y", str(rows), command)
    time.sleep(2.5)
    for step in steps:
        if isinstance(step, tuple) and step[0] == "wait":
            time.sleep(step[1])
        elif isinstance(step, tuple) and step[0] == "type":
            # At a typing pace: poste resolves each Space before the next key.
            for ch in step[1]:
                tmux("send-keys", "-t", name, "-l", ch)
                time.sleep(0.2 if ch == " " else 0.03)
        else:
            tmux("send-keys", "-t", name, step)
        time.sleep(0.25)
    time.sleep(0.8)
    screen = tmux("capture-pane", "-e", "-p", "-t", name)
    tmux("kill-session", "-t", name, check=False)
    bg, fg = THEMES[theme]
    return (f'<pre class="term" style="--cols:{cols};--term-bg:{bg};--term-fg:{fg}" role="img" '
            f'aria-label="{html.escape(alt)}">{to_html(screen)}</pre>')


def main(names):
    unknown = [n for n in names if n not in SCENES]
    if unknown:
        sys.exit("unknown scenes: " + ", ".join(unknown))
    if not shutil.which("tmux"):
        sys.exit("needs tmux")
    index = INDEX.read_text()
    with tempfile.TemporaryDirectory() as home:
        os.makedirs(f"{home}/cfg/poste")
        binary = f"{home}/poste"
        subprocess.run(["go", "build", "-o", binary, "."], cwd=ROOT, check=True)
        # A server whose panes keep 24-bit colour, separate from the user's.
        tmux("kill-server", check=False)
        tmux("-f", "/dev/null", "new-session", "-d", "-s", "keep")
        tmux("set", "-g", "default-terminal", "tmux-256color")
        tmux("set", "-as", "terminal-features", ",*:RGB")
        try:
            for name in names or SCENES:
                theme, cols, rows, alt, steps = SCENES[name]
                block = capture(binary, home, name, theme, cols, rows, alt, steps)
                pattern = re.compile(r"(<!-- capture:%s -->).*?(<!-- /capture:%s -->)" % (name, name), re.S)
                if not pattern.search(index):
                    print(f"skip {name}: no marker in index.html")
                    continue
                index = pattern.sub(lambda m: m.group(1) + block + m.group(2), index)
                print("captured", name)
        finally:
            tmux("kill-server", check=False)
    INDEX.write_text(index)


if __name__ == "__main__":
    main(sys.argv[1:])
