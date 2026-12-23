// Boots the OpenKara website preview: the real Go/MyGo app compiled to
// WebAssembly, running against the bundled sample library in an in-memory
// filesystem. The song is loaded paused so the first frame matches the poster
// on the landing page; the landing page starts and pauses it by scrolling.
(async () => {
  const params = new URLSearchParams(location.search);
  const lang = params.get("lang") === "zh-CN" ? "zh-CN" : "en";
  const theme = params.get("theme") === "light" ? "light" : "dark";
  document.documentElement.dataset.theme = theme;

  // The landing page shows this fixed-size frame scaled to its stage. MyGo
  // sizes its canvas from devicePixelRatio on every frame, so report the
  // density the frame is shown at and the app stays sharp at any scale.
  if (frameElement) {
    Object.defineProperty(window, "devicePixelRatio", {
      get: () =>
        parent.devicePixelRatio *
        (frameElement.getBoundingClientRect().width / innerWidth),
    });
  }
  // Browsers suspend an AudioContext until the visitor interacts, which stops
  // the playback clock. The sample songs are silent, so without one MyGo keeps
  // time on its own and the demo plays on scroll.
  window.AudioContext = undefined;
  document.documentElement.lang = lang;
  const canvasHost = document.getElementById("mygo");
  if (canvasHost) {
    canvasHost.setAttribute("role", "img");
    canvasHost.setAttribute(
      "aria-label",
      lang === "zh-CN"
        ? "OpenKara 桌面应用演示，展示同步歌词、分轨混音滑块和播放控制"
        : "OpenKara desktop app preview showing synced lyrics, stem mixer sliders, and playback controls",
    );
  }

  const fail = (error) => {
    console.error("openkara preview:", error);
    parent.postMessage({ type: "openkara-preview-failed" }, location.origin);
  };

  try {
    const libraryResponse = fetch("sample.tar.gz");
    const wasmResponse = fetch("app.wasm");

    const packed = await (await libraryResponse).arrayBuffer();
    const tarBytes = new Uint8Array(
      await new Response(
        new Blob([packed]).stream().pipeThrough(new DecompressionStream("gzip")),
      ).arrayBuffer(),
    );
    const entries = readTarBytes(tarBytes);
    for (const entry of entries) {
      const path = "/preview/" + entry.name.replace(/\/$/, "");
      if (entry.type === "5") window.__memfs.mkdirp(path);
      else if (entry.type === "0" || entry.type === "\0")
        window.__memfs.writeFile(path, entry.data);
    }
    window.__memfs.mkdirp("/preview/data");
    window.__memfs.writeFile(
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
      OPENKARA_DATA_DIR: "/preview/data",
      OPENKARA_LIBRARY_ROOT: "/preview/library",
    };
    const response = await wasmResponse;
    let result;
    try {
      result = await WebAssembly.instantiateStreaming(response.clone(), go.importObject);
    } catch {
      result = await WebAssembly.instantiate(await response.arrayBuffer(), go.importObject);
    }
    await go.run(result.instance);
  } catch (error) {
    fail(error);
  }
})();
