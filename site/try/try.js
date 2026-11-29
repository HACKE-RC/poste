// Runs poste's demo (cmd/poste-web, built by scripts/wasm.sh) in xterm.js.
// Go and the page meet through window globals: Go defines posteInput,
// posteResize, posteStart and posteStop; the page defines posteOutput,
// posteReady and posteExit.
(() => {
  const $ = (id) => document.getElementById(id);
  const overlay = $("overlay"), loading = $("loading"), fill = $("fill");
  const loadingText = $("loading-text"), message = $("message");
  const messageText = $("message-text"), messageAction = $("message-action");
  const restart = $("restart");

  const keys = { esc: "\x1b", tab: "\t", up: "\x1b[A", down: "\x1b[B", enter: "\r", "ctrl+k": "\x0b" };
  let running = false, restarting = false;

  const term = new Terminal({
    fontFamily: '"JetBrains Mono", ui-monospace, monospace',
    fontSize: 14,
    lineHeight: 1.15,
    cursorBlink: false,
    cursorStyle: "bar",
    allowTransparency: false,
    scrollback: 0,
    // Without a TTY, Bubble Tea writes "\n" expecting the terminal to return
    // to the first column as well, as a cooked TTY does.
    convertEol: true,
    macOptionIsMeta: true,
    allowProposedApi: true,
    // Catppuccin Mocha, as on the rest of the site; posteStart is given the
    // same theme so poste paints in it too.
    theme: {
      background: "#1e1e2e", foreground: "#cdd6f4", cursor: "#f5e0dc", cursorAccent: "#1e1e2e",
      selectionBackground: "#585b70",
    },
  });
  const theme = "catppuccin-mocha";
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  // Measure text by grapheme cluster, as poste does, so a Devanagari vowel
  // sign shares its letter's cell instead of taking one of its own.
  term.loadAddon(new UnicodeGraphemesAddon.UnicodeGraphemesAddon());
  term.unicode.activeVersion = "15-graphemes";

  // Readable at 100 columns where there is room, never below 9px.
  function size() {
    const box = $("terminal").getBoundingClientRect();
    if (!box.width || !box.height) return;
    const px = Math.max(9, Math.min(15, Math.floor(box.width / (100 * 0.6))));
    if (term.options.fontSize !== px) term.options.fontSize = px;
    fit.fit();
  }

  function show(text, action, onAction) {
    loading.hidden = true;
    message.hidden = false;
    overlay.hidden = false;
    messageText.textContent = text;
    messageAction.textContent = action;
    messageAction.onclick = onAction;
  }

  function progress(got, total) {
    const mb = (n) => (n / 1048576).toFixed(1);
    if (total) {
      fill.style.transform = `scaleX(${Math.min(1, got / total)})`;
      loadingText.textContent = `Loading poste · ${mb(Math.min(got, total))} of ${mb(total)} MB`;
    } else {
      loadingText.textContent = `Loading poste · ${mb(got)} MB`;
    }
  }

  // Downloads, unpacks and compiles poste in one pass: the browser compiles
  // each part of the module as it arrives instead of after the whole file.
  // zstd packs it a quarter smaller than gzip; browsers cannot unpack zstd
  // themselves, so zstd.js does, as it arrives.
  async function compile(url) {
    const [response, unpack] = await Promise.all([fetch(url), zstdDecompressStream()]);
    if (!response.ok) throw new Error(`the download failed (HTTP ${response.status})`);
    const total = Number(response.headers.get("content-length")) || 0;
    let got = 0;
    const body = response.body
      .pipeThrough(new TransformStream({
        transform(chunk, controller) {
          progress((got += chunk.length), total);
          controller.enqueue(chunk);
        },
        flush() {
          loadingText.textContent = "Starting";
        },
      }))
      .pipeThrough(unpack);
    return WebAssembly.compileStreaming(new Response(body, { headers: { "Content-Type": "application/wasm" } }));
  }

  // Bold and italic load with the regular face: the renderer keeps each glyph
  // as first drawn, so one drawn before its face arrived would stay wrong.
  async function openTerminal() {
    await Promise.all(["", "bold ", "italic "].map((style) => document.fonts.load(`${style}14px "JetBrains Mono"`)));
    term.open($("terminal"));
    // poste pads each Devanagari group with no-break spaces to the cells it
    // needs (internal/terminaltext). Joining a group with its padding has
    // the renderer shape it as one string, so vowel signs and conjuncts join
    // up instead of each grapheme being drawn in a cell of its own.
    term.registerCharacterJoiner((text) =>
      Array.from(text.matchAll(/[\p{Script=Devanagari}\u200c\u200d]+\u00a0+/gu), (m) => [m.index, m.index + m[0].length]));
    try {
      term.loadAddon(new WebglAddon.WebglAddon());
    } catch {
      // The DOM renderer draws the same cells, a little slower.
    }
    size();
    new ResizeObserver(() => requestAnimationFrame(size)).observe($("terminal"));
  }

  function start() {
    overlay.hidden = true;
    running = true;
    restart.hidden = false;
    term.reset();
    size();
    window.posteStart(term.cols, term.rows, theme);
    term.focus();
  }

  window.posteOutput = (text) => term.write(text);
  window.posteReady = start;
  window.posteExit = () => {
    running = false;
    if (restarting) {
      restarting = false;
      start();
      return;
    }
    restart.hidden = true;
    show("You quit poste.", "Start again", start);
  };

  term.onData((data) => running && window.posteInput(data));
  term.onBinary((data) => running && window.posteInput(data));
  term.onResize(({ cols, rows }) => running && window.posteResize(cols, rows));

  restart.addEventListener("click", () => {
    if (!running) return start();
    restarting = true;
    window.posteStop();
  });

  for (const button of document.querySelectorAll("#keys button")) {
    // Keep the terminal focused, so a tap does not close the phone's keyboard.
    button.addEventListener("pointerdown", (e) => e.preventDefault());
    button.addEventListener("click", () => {
      if (button.hasAttribute("data-type")) return term.focus();
      const key = button.dataset.key;
      if (running) window.posteInput(keys[key] ?? key);
    });
  }

  // A page prerendered from a Try link starts poste before it is shown, when
  // the terminal cannot take focus yet.
  document.addEventListener("prerenderingchange", () => term.focus());

  async function boot() {
    if (!("compileStreaming" in WebAssembly)) {
      show("This browser cannot run the demo. Try a recent Chrome, Firefox or Safari.", "Install instead", () => (location.href = "../#install"));
      return;
    }
    try {
      // The download takes longest, so it starts at once and the terminal is
      // set up while it runs.
      const [module] = await Promise.all([compile("poste.wasm.zst"), openTerminal()]);
      const go = new Go();
      const instance = await WebAssembly.instantiate(module, go.importObject);
      go.run(instance).then(() => {
        running = false;
        restart.hidden = true;
        show("poste stopped. Reload the page to run it again.", "Reload", () => location.reload());
      });
    } catch (error) {
      show(`The demo could not start: ${error.message}.`, "Try again", () => location.reload());
    }
  }

  boot();
})();
