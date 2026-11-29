// Unpacks zstd as it streams in, with zstd's own decoder compiled to
// WebAssembly (vendor/zstddec.js): several times faster than a JavaScript
// decoder, which on a phone decides whether unpacking keeps up with the
// download. scripts/wasm-smoke.mjs uses it too.
globalThis.zstdDecompressStream = async () => {
  const bytes = Uint8Array.from(atob(globalThis.zstddecWasm), (c) => c.charCodeAt(0));
  const { instance } = await WebAssembly.instantiate(bytes, { env: { emscripten_notify_memory_growth() {} } });
  const z = instance.exports;
  const outSize = z.ZSTD_DStreamOutSize();
  const out = z.malloc(outSize);
  // ZSTD_inBuffer and ZSTD_outBuffer: pointer, size and position, 32 bits each.
  const inDesc = z.malloc(12);
  const outDesc = z.malloc(12);
  const dctx = z.ZSTD_createDCtx();
  let src = 0;
  let srcSize = 0;
  // 0 once a frame is complete; an empty input is not one.
  let ret = 1;

  // Memory can grow during any call, which detaches earlier views of it, so
  // each access takes a fresh one.
  const view = () => new DataView(z.memory.buffer);
  const set = (desc, ptr, size) => {
    const v = view();
    v.setUint32(desc, ptr, true);
    v.setUint32(desc + 4, size, true);
    v.setUint32(desc + 8, 0, true);
  };

  function push(chunk, emit) {
    if (chunk.length > srcSize) {
      if (src) z.free(src);
      src = z.malloc((srcSize = chunk.length));
    }
    new Uint8Array(z.memory.buffer).set(chunk, src);
    set(inDesc, src, chunk.length);
    for (;;) {
      set(outDesc, out, outSize);
      ret = z.ZSTD_decompressStream(dctx, outDesc, inDesc);
      // Errors are small negative codes: size_t is 32 bits here.
      if (ret < 0) throw new Error(`the download is damaged (zstd error ${-ret})`);
      const made = view().getUint32(outDesc + 8, true);
      if (made) emit(new Uint8Array(z.memory.buffer).slice(out, out + made));
      // The chunk is done once it is all read and the output had room to
      // spare: a full output may have more waiting behind it.
      if (view().getUint32(inDesc + 8, true) === chunk.length && made < outSize) return;
    }
  }

  return new TransformStream({
    transform(chunk, controller) {
      push(chunk, (data) => controller.enqueue(data));
    },
    flush() {
      if (ret !== 0) throw new Error("the download ended early");
    },
  });
};
