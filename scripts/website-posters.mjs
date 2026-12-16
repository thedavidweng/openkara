// Shoots the landing page posters from the built preview (website/dist, after
// "docs:build" and scripts/build-website-preview.sh), so they show the app's
// current UI, at 2x for high-density screens. Writes {en,zh-CN}-{dark,light}.webp into the directory given as
// the first argument, website/public/img/preview by default.
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { extname, join } from "node:path";
import { chromium } from "playwright-core";

const out = process.argv[2] ?? "website/public/img/preview";
const root = "website/dist";
// The size, song and position AppPreview.tsx shows: One Last Kiss at 1:03.
const width = 1426;
const height = 803;
const song = "497e71c2f63afd026ce1fb70b4d309471f06bdea1e65bc2be9a898dd0e55ff45";
const positionMs = 63000;

const types = { ".html": "text/html", ".js": "text/javascript", ".wasm": "application/wasm" };
const server = createServer(async (req, res) => {
  let path = join(root, new URL(req.url, "http://localhost").pathname);
  if (path.endsWith("/")) path += "index.html";
  try {
    const body = await readFile(path);
    res.writeHead(200, { "content-type": types[extname(path)] ?? "application/octet-stream" });
    res.end(body);
  } catch {
    res.writeHead(404).end();
  }
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;

await mkdir(out, { recursive: true });
const browser = await chromium.launch();
for (const lang of ["en", "zh-CN"]) {
  for (const theme of ["dark", "light"]) {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
    // The preview reports to its parent, which is itself when opened directly.
    await page.addInitScript(() =>
      window.addEventListener("message", (event) => {
        const type = event.data?.type;
        if (type === "openkara-preview-ready" || type === "openkara-preview-failed") window.previewStatus = type;
      }),
    );
    await page.goto(`${origin}/preview/?lang=${lang}&theme=${theme}&song=${song}&t=${positionMs}`);
    const status = await page.waitForFunction(() => window.previewStatus, null, { timeout: 180_000 });
    const result = await status.jsonValue();
    if (result !== "openkara-preview-ready") throw new Error(`${lang}-${theme}: ${result}`);
    // Let artwork and the lyric layout settle after the first frame.
    await page.waitForTimeout(1500);
    const png = await page.screenshot();
    const webp = await page.evaluate(async (base64) => {
      const image = await createImageBitmap(await (await fetch(`data:image/png;base64,${base64}`)).blob());
      const canvas = new OffscreenCanvas(image.width, image.height);
      canvas.getContext("2d").drawImage(image, 0, 0);
      const blob = await canvas.convertToBlob({ type: "image/webp", quality: 0.82 });
      return Array.from(new Uint8Array(await blob.arrayBuffer()));
    }, png.toString("base64"));
    await writeFile(join(out, `${lang}-${theme}.webp`), Uint8Array.from(webp));
    await page.close();
    console.log(`${lang}-${theme}.webp`);
  }
}
await browser.close();
server.close();
