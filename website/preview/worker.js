// Runs the OpenKara website demo: the real Go/MyGo app compiled to WebAssembly,
// against the bundled sample library in an in-memory filesystem. It runs in a
// worker because starting the app keeps a thread busy for seconds, which would
// freeze the landing page. MyGo expects a document, so this file stands in for
// the few parts of the DOM it uses and draws to the page's OffscreenCanvas.
//
// Query: lang, theme, song, t (see main_js.go), and sidebar=0 to start with the
// sidebar closed. The page sends { type: "init", canvases, width, height, scale,
// reducedMotion } once, then "scale", "visibility", "input", "act", "play" and
// "pause".
// The worker answers "openkara-preview-ready" or "openkara-preview-failed", and
// "cursor", "caret", "inputmode" and "windows", how many canvases show a window,
// as they change, and "tree", the elements the front window shows.
importScripts("memfs.js", "tar.js", "wasm_exec.js");

const params = new URLSearchParams(location.search);
const lang = params.get("lang") === "zh-CN" ? "zh-CN" : "en";
const theme = params.get("theme") === "light" ? "light" : "dark";

const view = { canvases: [], width: 0, height: 0, reducedMotion: false };
let started;
const init = new Promise((resolve) => (started = resolve));

class FakeElement {
  listeners = new Map();
  children = [];
  value = "";

  constructor(tag) {
    const element = this;
    this.tag = tag;
    this.style = new Proxy(
      {},
      {
        set(style, name, value) {
          if (style[name] === value) return true;
          style[name] = value;
          if (name === "cursor") postMessage({ type: "cursor", cursor: value });
          if (tag === "textarea" && name === "top") {
            postMessage({
              type: "caret",
              left: element.style.left,
              top: value,
            });
          }
          return true;
        },
      },
    );
  }

  addEventListener(type, listener) {
    this.listeners.set(type, [...(this.listeners.get(type) ?? []), listener]);
  }

  removeEventListener(type, listener) {
    this.listeners.set(
      type,
      (this.listeners.get(type) ?? []).filter((other) => other !== listener),
    );
  }

  dispatch(type, properties = {}) {
    const event = {
      type,
      preventDefault() {},
      stopPropagation() {},
      ...properties,
    };
    for (const listener of this.listeners.get(type) ?? []) listener(event);
  }

  appendChild(child) {
    this.children.push(child);
    return child;
  }

  getBoundingClientRect() {
    const { width, height } = view;
    return {
      x: 0,
      y: 0,
      left: 0,
      top: 0,
      right: width,
      bottom: height,
      width,
      height,
    };
  }

  focus() {
    if (document.activeElement === this) return;
    document.activeElement = this;
    this.dispatch("focus");
  }

  blur() {
    if (document.activeElement !== this) return;
    document.activeElement = document.body;
    this.dispatch("blur");
  }

  contains(other) {
    return (
      other === this || this.children.some((child) => child.contains(other))
    );
  }

  setAttribute(name, value) {
    if (name === "inputmode") postMessage({ type: "inputmode", mode: value });
  }

  setPointerCapture() {}

  remove() {
    if (windows.length > 1 && this.contains(windows.at(-1).canvas)) {
      windows.pop();
      postMessage({ type: "windows", count: windows.length });
    }
  }
}

// The app's windows that are open: its main one and, over it, Settings. MyGo
// makes a canvas and a textarea for each, asks the canvas for WebGL 2, and draws
// the window to the next of the page's canvases. Its only other canvas has a 2D
// context, to measure text.
const windows = [];
let textarea;

class FakeCanvas extends FakeElement {
  target = new OffscreenCanvas(1, 1);

  constructor() {
    super("canvas");
  }

  get width() {
    return this.target.width;
  }

  set width(width) {
    this.target.width = width;
  }

  get height() {
    return this.target.height;
  }

  set height(height) {
    this.target.height = height;
  }

  getContext(type, options) {
    if (type === "webgl2") {
      this.target = view.canvases[windows.length] ?? this.target;
      windows.push({ canvas: this, textarea });
      postMessage({ type: "windows", count: windows.length });
    }
    return this.target.getContext(type, options);
  }
}

const root = new FakeElement("div");
const fakeDocument = new FakeElement("document");
Object.assign(fakeDocument, {
  hidden: false,
  head: new FakeElement("head"),
  body: new FakeElement("body"),
  documentElement: Object.assign(new FakeElement("html"), {
    getAttribute: (name) => (name === "data-mygo-theme" ? theme : null),
  }),
  fullscreenElement: null,
  hasFocus: () => true,
  getElementById: (id) => (id === "mygo" ? root : null),
  createElement(tag) {
    if (tag === "canvas") return new FakeCanvas();
    const element = new FakeElement(tag);
    if (tag === "textarea") textarea = element;
    return element;
  },
});
fakeDocument.activeElement = fakeDocument.body;

const stored = new Map();
class FakeObserver {
  observe() {}
  disconnect() {}
}
Object.assign(globalThis, {
  document: fakeDocument,
  devicePixelRatio: 1,
  MutationObserver: FakeObserver,
  ResizeObserver: FakeObserver,
  // MyGo asks the screen for its size and the history for its state.
  get screen() {
    const { width, height } = view;
    return { width, height, availWidth: width, availHeight: height };
  },
  history: { state: null, length: 1 },
  getComputedStyle: () => ({ position: "relative" }),
  matchMedia: (query) => ({
    matches:
      query.includes("pointer: fine") ||
      (query.includes("reduced-motion") && view.reducedMotion),
    addEventListener() {},
  }),
  localStorage: {
    getItem: (key) => stored.get(key) ?? null,
    setItem: (key, value) => stored.set(key, String(value)),
    removeItem: (key) => stored.delete(key),
  },
  // The demo opens no dialogs or pages over the site.
  alert() {},
  confirm: () => false,
  open: () => null,
});

// The song is loaded paused, so the app falls quiet once lyrics and artwork are
// in: it asks for no more frames. A timer runs only once Go has nothing left to
// run, however late, so its delay says how slow the machine is and not whether
// the app is done. The poster may go when the last frame is drawn, which the GPU
// can finish long after the calls.
let frames = 0;
const nextFrame = requestAnimationFrame;
globalThis.requestAnimationFrame = (callback) => {
  frames++;
  return nextFrame(callback);
};
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
globalThis.previewLoaded = async () => {
  for (let quiet = 0; quiet < 8;) {
    const before = frames;
    await sleep(20);
    quiet = frames === before ? quiet + 1 : 0;
  }
  const gl = view.canvases[0].getContext("webgl2");
  if (gl) {
    const drawn = gl.fenceSync(gl.SYNC_GPU_COMMANDS_COMPLETE, 0);
    gl.flush();
    while (gl.clientWaitSync(drawn, 0, 0) === gl.TIMEOUT_EXPIRED)
      await sleep(10);
    gl.deleteSync(drawn);
  }
  nextFrame(() => postMessage({ type: "openkara-preview-ready" }));
};

// What the app shows, as assistive technology reads it (serveAccess in
// main_js.go), goes to the page after frames, a few times a second. "acted" is
// the last of the page's actions the tree is known to follow.
const TREE_EVERY = 200;
const asked = [];
let acted = 0;
let treeFrames = -1;
let front;
const ask = (method, params, answered) => {
  asked.push(answered);
  openkaraPreview.ask(JSON.stringify({ method, params }));
};
globalThis.previewAnswer = (line) => asked.shift()?.(line);
const readTree = () => {
  if (!globalThis.openkaraPreview?.ask || treeFrames === frames) {
    setTimeout(readTree, TREE_EVERY);
    return;
  }
  treeFrames = frames;
  const seq = acted;
  ask("windows", {}, (list) => {
    front = JSON.parse(list).result.windows.at(-1).id;
    ask("tree", { window: front }, (line) => {
      postMessage({ type: "tree", seq, tree: JSON.parse(line).result });
      setTimeout(readTree, TREE_EVERY);
    });
  });
};
readTree();

onmessage = ({ data }) => {
  switch (data.type) {
    case "init":
      Object.assign(view, data);
      devicePixelRatio = data.scale;
      started();
      break;
    case "scale":
      devicePixelRatio = data.scale;
      dispatchEvent(new Event("resize"));
      break;
    case "visibility":
      fakeDocument.hidden = data.hidden;
      fakeDocument.dispatch("visibilitychange");
      break;
    case "input": {
      const target = windows.at(-1)[data.target];
      if (data.event === "blur") target.blur();
      else target.dispatch(data.event, data.properties);
      break;
    }
    case "act":
      acted = data.seq;
      treeFrames = -1;
      ask("act", { window: front, id: data.id, action: data.action });
      break;
    default:
      globalThis.openkaraPreview?.[data.type]();
  }
};

(async () => {
  // Download, compile and unpack before the page's canvas arrives.
  const compiling = WebAssembly.compileStreaming(fetch("app.wasm"));
  const sample = await fetch("sample.tar.gz");
  const tar = await new Response(
    sample.body.pipeThrough(new DecompressionStream("gzip")),
  ).arrayBuffer();
  for (const entry of readTarBytes(new Uint8Array(tar))) {
    const path = "/preview/" + entry.name.replace(/\/$/, "");
    if (entry.type === "5") __memfs.mkdirp(path);
    else if (entry.type === "0" || entry.type === "\0")
      __memfs.writeFile(path, entry.data);
  }
  __memfs.mkdirp("/preview/data");
  __memfs.writeFile(
    "/preview/data/config.json",
    new TextEncoder().encode(
      JSON.stringify({
        language: lang,
        theme_preference: theme,
        ui_style: "tactile",
        stem_mode: "four_stem",
        update_policy: "manual",
      }),
    ),
  );

  const go = new Go();
  go.env = {
    HOME: "/preview",
    OPENKARA_DATA_DIR: "/preview/data",
    OPENKARA_LIBRARY_ROOT: "/preview/library",
    MYGO_AUTOMATION: "/preview/automation.sock",
  };
  const app = await compiling;
  await init;
  await go.run(await WebAssembly.instantiate(app, go.importObject));
  throw new Error("the app exited");
})().catch((error) => {
  console.error("openkara preview:", error);
  postMessage({ type: "openkara-preview-failed" });
});
