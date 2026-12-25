
// Minimal in-memory Node-like fs for Go's js/wasm runtime, which ships only
// an ENOSYS stub. The website preview keeps its sample library here.
(function () {
  const ENOENT = () => { const e = new Error("ENOENT"); e.code = "ENOENT"; return e; };
  const EEXIST = () => { const e = new Error("EEXIST"); e.code = "EEXIST"; return e; };
  const ENOTDIR = () => { const e = new Error("ENOTDIR"); e.code = "ENOTDIR"; return e; };
  const EISDIR = () => { const e = new Error("EISDIR"); e.code = "EISDIR"; return e; };
  const ENOTEMPTY = () => { const e = new Error("ENOTEMPTY"); e.code = "ENOTEMPTY"; return e; };
  const nodes = new Map();
  let ino = 1;
  let panic = "";
  const norm = (p) => {
    p = String(p);
    const abs = p.startsWith("/");
    const parts = [];
    for (const s of p.split("/")) {
      if (!s || s === ".") continue;
      if (s === "..") parts.pop(); else parts.push(s);
    }
    return (abs ? "/" : "") + parts.join("/") || (abs ? "/" : ".");
  };
  const mk = (type, mode) => ({ type, mode, data: new Uint8Array(0), children: new Map(), mtime: Date.now(), ino: ino++ });
  nodes.set("/", mk("dir", 0o755));
  const parentOf = (p) => { const i = p.lastIndexOf("/"); return i <= 0 ? "/" : p.slice(0, i); };
  const baseOf = (p) => p.slice(p.lastIndexOf("/") + 1);
  function lookup(p) { return nodes.get(norm(p)); }
  function mkdirp(p) {
    p = norm(p);
    if (nodes.has(p)) return;
    const parent = parentOf(p);
    mkdirp(parent);
    const d = mk("dir", 0o755);
    nodes.set(p, d);
    nodes.get(parent).children.set(baseOf(p), d);
  }
  mkdirp("/tmp");
  const fds = new Map();
  let nextFd = 10;
  const statOf = (n) => ({
    dev: 1, ino: n.ino, mode: (n.type === "dir" ? 0o040000 : 0o100000) | n.mode, nlink: 1, uid: 0, gid: 0, rdev: 0,
    size: n.type === "dir" ? 0 : n.data.length, blksize: 4096, blocks: 0,
    atimeMs: n.mtime, mtimeMs: n.mtime, ctimeMs: n.mtime, birthtimeMs: n.mtime,
    isDirectory: () => n.type === "dir", isFile: () => n.type === "file", isSymbolicLink: () => false,
  });
  const api = {
    constants: { O_WRONLY: 1, O_RDWR: 2, O_CREAT: 64, O_EXCL: 128, O_TRUNC: 512, O_APPEND: 1024, O_DIRECTORY: 65536 },
    open(path, flags, mode, cb) {
      path = norm(path);
      let n = nodes.get(path);
      if (!n) {
        if (!(flags & 64)) return cb(ENOENT());
        const parent = nodes.get(parentOf(path));
        if (!parent || parent.type !== "dir") return cb(ENOENT());
        n = mk("file", mode || 0o644);
        nodes.set(path, n);
        parent.children.set(baseOf(path), n);
      } else if (flags & 64 && flags & 128) {
        return cb(EEXIST());
      }
      if (flags & 512 && n.type === "file") n.data = new Uint8Array(0);
      const fd = nextFd++;
      fds.set(fd, { n, pos: flags & 1024 ? n.data.length : 0, append: !!(flags & 1024), path });
      cb(null, fd);
    },
    close(fd, cb) { fds.delete(fd); cb(null); },
    read(fd, buffer, offset, length, position, cb) {
      const f = fds.get(fd); if (!f) return cb(ENOENT());
      const pos = position === null || position === undefined ? f.pos : position;
      const end = Math.min(f.n.data.length, pos + length);
      const n = Math.max(0, end - pos);
      buffer.set(f.n.data.subarray(pos, pos + n), offset);
      if (position === null || position === undefined) f.pos = pos + n;
      cb(null, n);
    },
    // Go reports its panics with it, a few characters at a time.
    writeSync(fd, buffer) {
      const lines = (panic + new TextDecoder().decode(buffer)).split("\n");
      panic = lines.pop();
      if (lines.length) console.error(lines.join("\n"));
      return buffer.length;
    },
    write(fd, buffer, offset, length, position, cb) {
      if (fd === 1 || fd === 2) {
        let s = new TextDecoder().decode(buffer.subarray(offset, offset + length));
        console.log(s.replace(/\n$/, ""));
        return cb(null, length);
      }
      const f = fds.get(fd); if (!f) return cb(ENOENT());
      let pos = position === null || position === undefined ? f.pos : position;
      if (f.append) pos = f.n.data.length;
      const need = pos + length;
      if (need > f.n.data.length) { const d = new Uint8Array(need); d.set(f.n.data); f.n.data = d; }
      f.n.data.set(buffer.subarray(offset, offset + length), pos);
      if (position === null || position === undefined) f.pos = pos + length;
      f.n.mtime = Date.now();
      cb(null, length);
    },
    fstat(fd, cb) { const f = fds.get(fd); if (!f) return cb(ENOENT()); cb(null, statOf(f.n)); },
    stat(path, cb) { const n = lookup(path); if (!n) return cb(ENOENT()); cb(null, statOf(n)); },
    lstat(path, cb) { const n = lookup(path); if (!n) return cb(ENOENT()); cb(null, statOf(n)); },
    ftruncate(fd, length, cb) {
      const f = fds.get(fd); if (!f) return cb(ENOENT());
      const d = new Uint8Array(length); d.set(f.n.data.subarray(0, Math.min(length, f.n.data.length))); f.n.data = d; cb(null);
    },
    truncate(path, length, cb) {
      const n = lookup(path); if (!n) return cb(ENOENT());
      const d = new Uint8Array(length); d.set(n.data.subarray(0, Math.min(length, n.data.length))); n.data = d; cb(null);
    },
    mkdir(path, perm, cb) {
      path = norm(path);
      if (nodes.has(path)) return cb(EEXIST());
      const parent = nodes.get(parentOf(path));
      if (!parent || parent.type !== "dir") return cb(ENOENT());
      const d = mk("dir", perm || 0o755); nodes.set(path, d); parent.children.set(baseOf(path), d); cb(null);
    },
    readdir(path, cb) { const n = lookup(path); if (!n) return cb(ENOENT()); if (n.type !== "dir") return cb(ENOTDIR()); cb(null, [...n.children.keys()]); },
    rmdir(path, cb) { api.unlink(path, cb); },
    unlink(path, cb) {
      path = norm(path);
      const n = nodes.get(path); if (!n) return cb(ENOENT());
      if (n.type === "dir" && n.children.size) return cb(ENOTEMPTY());
      nodes.delete(path);
      const parent = nodes.get(parentOf(path)); if (parent) parent.children.delete(baseOf(path));
      cb(null);
    },
    rename(from, to, cb) {
      from = norm(from); to = norm(to);
      const n = nodes.get(from); if (!n) return cb(ENOENT());
      const parent = nodes.get(parentOf(to)); if (!parent || parent.type !== "dir") return cb(ENOENT());
      const move = (src, dst) => {
        const node = nodes.get(src);
        nodes.delete(src);
        const sp = nodes.get(parentOf(src)); if (sp) sp.children.delete(baseOf(src));
        nodes.set(dst, node); nodes.get(parentOf(dst)).children.set(baseOf(dst), node);
        if (node.type === "dir") for (const c of [...node.children.keys()]) move(src + "/" + c, dst + "/" + c);
      };
      nodes.delete(to);
      move(from, to);
      cb(null);
    },
    fsync(fd, cb) { cb(null); },
    chmod(path, mode, cb) { cb(null); },
    fchmod(fd, mode, cb) { cb(null); },
    chown() {}, fchown() {}, lchown() {},
    utimes(path, a, m, cb) { cb(null); },
    link(a, b, cb) { cb(ENOENT()); },
    symlink(a, b, cb) { cb(ENOENT()); },
    readlink(path, cb) { cb(ENOENT()); },
  };
  globalThis.fs = api;
  globalThis.__memfs = { nodes, mkdirp, writeFile(path, bytes) {
    path = norm(path); mkdirp(parentOf(path));
    const n = mk("file", 0o644); n.data = bytes; nodes.set(path, n); nodes.get(parentOf(path)).children.set(baseOf(path), n);
  } };
})();
