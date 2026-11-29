// Runs the browser demo built by scripts/wasm.sh under Node, through the same
// globals site/try/try.js uses, and checks that it draws the inbox in the
// theme the page asks for, moves to another message, and quits.
//
//   node scripts/wasm-smoke.mjs [dir]     # dir defaults to site/try
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// The page's own zstd decoder, so the test unpacks the module as the page does.
await import(new URL("../site/try/vendor/zstddec.js", import.meta.url).href);
await import(new URL("../site/try/zstd.js", import.meta.url).href);

const dir = process.argv[2] ?? "site/try";
await import(pathToFileURL(path.resolve(dir, "wasm_exec.js")).href);

let screen = "";
let exited = false;
globalThis.posteOutput = (text) => { screen += text; };
globalThis.posteExit = () => { exited = true; };
globalThis.posteReady = () => globalThis.posteStart(120, 32, "catppuccin-mocha");

const until = (what, ok) => new Promise((resolve, reject) => {
  const deadline = Date.now() + 15000;
  const tick = () => {
    if (ok()) return resolve();
    if (Date.now() > deadline) return reject(new Error(`timed out waiting for ${what}`));
    setTimeout(tick, 50);
  };
  tick();
});

const go = new Go();
const packed = new Blob([fs.readFileSync(path.resolve(dir, "poste.wasm.zst"))]).stream();
const bytes = await new Response(packed.pipeThrough(await zstdDecompressStream())).arrayBuffer();
const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
go.run(instance);

try {
  await until("the inbox", () => screen.includes("Mira Chen") && screen.includes("A small idea for Friday"));
  // Painted on Catppuccin Mocha's base (#1e1e2e), not poste's default.
  if (!/48[;:]2[;:]{1,2}30[;:]30[;:]46(?![0-9])/.test(screen)) throw new Error("the inbox is not in the requested theme");
  screen = "";
  // Studio North, two rows down, is the HTML mail.
  globalThis.posteInput("j");
  globalThis.posteInput("j");
  await until("the HTML mail", () => screen.includes("FIELD NOTES"));
  globalThis.posteInput("q");
  await until("poste to quit", () => exited);
} catch (error) {
  console.error(`wasm smoke test: ${error.message}`);
  process.exit(1);
}
console.log("wasm smoke test: inbox drawn, HTML mail opened, quit cleanly");
process.exit(0);
