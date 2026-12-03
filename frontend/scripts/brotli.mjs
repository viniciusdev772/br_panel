// Writes "<file>.br" next to every text file of the static export (out/). The Go server embeds them
// and answers `Accept-Encoding: br` with them (internal/server/static.go): Go's standard library has
// no brotli encoder, so the build does it. Runs after `next build` (npm "postbuild").
import { brotliCompressSync, constants } from "node:zlib";
import { readdirSync, readFileSync, statSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const out = join(dirname(fileURLToPath(import.meta.url)), "..", "out");
let files = 0, from = 0, to = 0;

function walk(dir) {
  for (const f of readdirSync(dir)) {
    const p = join(dir, f);
    if (statSync(p).isDirectory()) walk(p);
    else if (/\.(js|css|html|txt|svg|json)$/.test(f)) {
      const raw = readFileSync(p);
      const br = brotliCompressSync(raw, {
        params: { [constants.BROTLI_PARAM_QUALITY]: 11, [constants.BROTLI_PARAM_SIZE_HINT]: raw.length },
      });
      if (br.length >= raw.length) continue;
      writeFileSync(p + ".br", br);
      files++, (from += raw.length), (to += br.length);
    }
  }
}
walk(out);
console.log(`brotli: ${files} files, ${(from / 1024).toFixed(0)} KB -> ${(to / 1024).toFixed(0)} KB`);
