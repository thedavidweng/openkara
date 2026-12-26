// Shoots the landing page's pictures of the app from the built preview
// (website/dist, after "docs:build" and scripts/build-website-preview.sh), so
// they show the app's current UI. For each language and theme it writes the
// demo's desktop and phone posters and crops of the mixer and the song list,
// into the directory given as the first argument, website/public/img/preview
// by default. Arguments after it, as en-dark, shoot only those.
import { createServer } from "node:http";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { extname, join } from "node:path";
import { chromium } from "playwright-core";

const out = process.argv[2] ?? "website/public/img/preview";
const root = "website/dist";
// The window sizes, song and position of website/src/demo.ts: One Last Kiss at
// 1:03.
const desktop = { width: 1426, height: 803 };
const phone = { width: 460, height: 627 };
const song = "497e71c2f63afd026ce1fb70b4d309471f06bdea1e65bc2be9a898dd0e55ff45";
const positionMs = 63000;
// Where the desktop window shows them, with room for their shadows.
const mixerButton = [1272, 761];
const mixer = { x: 976, y: 475, width: 320.5, height: 255.5 };
const songs = { x: 0, y: 266, width: 258.5, height: 299 };

const types = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".wasm": "application/wasm",
};
const server = createServer(async (req, res) => {
  let path = join(root, new URL(req.url, "http://localhost").pathname);
  if (path.endsWith("/")) path += "index.html";
  try {
    const body = await readFile(path);
    res.writeHead(200, {
      "content-type": types[extname(path)] ?? "application/octet-stream",
    });
    res.end(body);
  } catch {
    res.writeHead(404).end();
  }
});
await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
const origin = `http://127.0.0.1:${server.address().port}`;

await mkdir(out, { recursive: true });
const browser = await chromium.launch();

async function open(name, viewport, deviceScaleFactor, query = "") {
  const page = await browser.newPage({ viewport, deviceScaleFactor });
  const [, lang, theme] = /^(.+)-(dark|light)$/.exec(name);
  await page.goto(
    `${origin}/preview/?lang=${lang}&theme=${theme}&song=${song}&t=${positionMs}${query}`,
  );
  const status = await page.waitForFunction(() => window.previewStatus, null, {
    timeout: 180_000,
  });
  const result = await status.jsonValue();
  if (result !== "openkara-preview-ready")
    throw new Error(`${name}: ${result}`);
  // Without a GPU the worker's frame can take seconds to reach the page.
  await page.waitForFunction(() => {
    const pixel = new OffscreenCanvas(1, 1).getContext("2d");
    pixel.drawImage(document.querySelector("canvas"), 0, 0, 1, 1);
    return pixel.getImageData(0, 0, 1, 1).data[3] > 0;
  });
  return page;
}

/** Takes a screenshot once that part stands still and differs from before. */
async function settled(page, clip, before) {
  const deadline = Date.now() + 60_000;
  for (let last; ;) {
    const png = await page.screenshot({ clip });
    if (last?.equals(png) && !before?.equals(png)) return png;
    if (Date.now() > deadline)
      throw new Error("poster did not settle within 60 seconds");
    last = png;
    // Longer than the lyrics show their scroll bar after moving.
    await page.waitForTimeout(1500);
  }
}

async function save(page, png, name, density) {
  const webp = await page.evaluate(
    async ({ base64, scale }) => {
      const png = await (await fetch(`data:image/png;base64,${base64}`)).blob();
      const image = await createImageBitmap(png);
      const canvas = new OffscreenCanvas(
        image.width * scale,
        image.height * scale,
      );
      const context = canvas.getContext("2d");
      context.imageSmoothingQuality = "high";
      context.drawImage(image, 0, 0, canvas.width, canvas.height);
      const blob = await canvas.convertToBlob({
        type: "image/webp",
        quality: 0.82,
      });
      return Array.from(new Uint8Array(await blob.arrayBuffer()));
    },
    {
      base64: png.toString("base64"),
      scale: density / (await page.evaluate(() => devicePixelRatio)),
    },
  );
  await writeFile(join(out, `${name}.webp`), Uint8Array.from(webp));
  console.log(`${name}.webp`);
}

async function shootPhone(name) {
  const page = await open(name, phone, 2, "&sidebar=0");
  await save(page, await settled(page), `${name}-phone`, 2);
  await page.close();
}

async function shootDesktop(name) {
  // The crops are shown larger than life, so they need more pixels.
  const page = await open(name, desktop, 4);
  await save(page, await settled(page), name, 2);
  await save(page, await settled(page, songs), `${name}-library`, 4);
  const stage = await settled(page, mixer);
  await page.mouse.click(...mixerButton);
  // Move off the button, whose tooltip would cover the mixer.
  await page.mouse.move(700, 400);
  await save(page, await settled(page, mixer, stage), `${name}-mixer`, 4);
  await page.close();
}

const all = ["en-dark", "en-light", "zh-CN-dark", "zh-CN-light"];
for (const name of process.argv.length > 3 ? process.argv.slice(3) : all) {
  await shootPhone(name);
  await shootDesktop(name);
}
await browser.close();
server.close();
