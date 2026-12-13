
function readTarBytes(buf) {
  const dec = new TextDecoder();
  const out = [];
  for (let off = 0; off + 512 <= buf.length; ) {
    const h = buf.subarray(off, off + 512);
    const name = dec.decode(h.subarray(0, 100)).replace(/\0.*$/, "");
    if (!name) break;
    const size = parseInt(dec.decode(h.subarray(124, 136)).replace(/\0.*$/, "").trim() || "0", 8);
    const type = String.fromCharCode(h[156]);
    const prefix = dec.decode(h.subarray(345, 500)).replace(/\0.*$/, "");
    out.push({ name: prefix ? prefix + "/" + name : name, type, data: buf.subarray(off + 512, off + 512 + size) });
    off += 512 + Math.ceil(size / 512) * 512;
  }
  return out;
}
