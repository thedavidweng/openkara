// Entry point of the embedded romanizer bundle. Built by generate.sh with
// esbuild; see that script for the exact dependency versions.
import { createRomanizer } from "lyric-romanizer";

const romanizer = createRomanizer({ japaneseDictPath: "embedded-dict/" });

export function romanize(lines, options) {
  romanizer.romanizeLines(lines, options ?? undefined).then(
    (r) => { globalThis.__out = JSON.stringify(r.lines); },
    (e) => { globalThis.__out = "ERROR: " + (e && e.message ? e.message : String(e)); },
  );
}

export function readOut() {
  return globalThis.__out ?? null;
}
