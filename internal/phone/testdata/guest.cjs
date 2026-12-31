// Exercise the embedded phone client over the real HTTPS service. Pairing links
// arrive on stdin only. Never print browser errors, URLs or authentication data.
const { chromium } = require("playwright-core");
const { readFileSync } = require("node:fs");

let step = "open browser";

// Runs in the page: nothing is cut off sideways and the tabs stay at the top.
function fitsScreen() {
  const tabs = document.querySelector(".seg").getBoundingClientRect();
  const controls = [...document.querySelectorAll("button, input")].filter((node) => node.checkVisibility({ visibilityProperty: true }) && !node.closest(".chips, .shelf"));
  return tabs.top >= 0 && tabs.bottom < 80 && document.getElementById("shell").getBoundingClientRect().bottom <= innerHeight &&
    controls.every((node) => { const box = node.getBoundingClientRect(); return box.left >= 0 && box.right <= innerWidth; });
}

// Runs in the page: the first visible text below the WCAG AA contrast of 4.5:1.
// Lyrics are left out, as lines other than the current one are dimmed on purpose.
function faintText() {
  const parse = (color) => { const [r, g, b, a = 1] = color.match(/[\d.]+/g).map(Number); return [r, g, b, a]; };
  const over = ([r, g, b, a], under) => [r, g, b].map((value, i) => value * a + under[i] * (1 - a));
  const luminance = (rgb) => rgb.map((value) => value / 255).map((value) => value <= 0.04045 ? value / 12.92 : ((value + 0.055) / 1.055) ** 2.4)
    .reduce((sum, value, i) => sum + value * [0.2126, 0.7152, 0.0722][i], 0);
  const backdrop = (node) => node ? over(parse(getComputedStyle(node).backgroundColor), backdrop(node.parentElement)) : [255, 255, 255];
  const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  while (texts.nextNode()) {
    const node = texts.currentNode.parentElement;
    if (!texts.currentNode.data.trim() || !node.checkVisibility({ visibilityProperty: true, opacityProperty: true }) || node.closest("#lyrics-list, :disabled, .sr-only, .toast")) continue;
    const behind = backdrop(node);
    const [light, dark] = [luminance(behind), luminance(over(parse(getComputedStyle(node).color), behind))].sort((a, b) => b - a);
    if ((light + 0.05) / (dark + 0.05) < 4.5) return node.outerHTML;
  }
  return "";
}

// Runs in the page: #panel-mic scrolls vertically (via the document on short
// viewports or internally on taller viewports) without horizontal overflow and
// brings every requested control cleanly into view without clipping.
function micReflows({ controls, expectMini }) {
  const panel = document.getElementById("panel-mic");
  const seg = document.querySelector(".seg");
  const mini = document.getElementById("mini");
  const miniVisible = mini.checkVisibility({ visibilityProperty: true });
  if (miniVisible !== expectMini) return false;
  if (document.documentElement.scrollWidth > innerWidth) return false;
  if (panel.scrollWidth > panel.clientWidth) return false;
  const docScroll = getComputedStyle(panel).overflowY === "visible";
  if (docScroll) {
    window.scrollTo(0, 0);
    const segRect = seg.getBoundingClientRect();
    const panelRect = panel.getBoundingClientRect();
    if (segRect.top < 0 || panelRect.top < segRect.bottom - 0.5) return false;
    if (miniVisible && mini.getBoundingClientRect().top < panelRect.bottom - 0.5) return false;
    const inViewport = (node) => {
      const box = node.getBoundingClientRect();
      return box.width > 0 && box.height > 0 &&
        box.left >= 0 && box.right <= innerWidth &&
        box.top >= -0.5 && box.bottom <= innerHeight + 0.5;
    };
    for (const selector of controls) {
      const node = document.querySelector(selector);
      if (!node || !node.checkVisibility({ visibilityProperty: true })) return false;
      node.scrollIntoView({ block: "nearest", inline: "nearest" });
      if (!inViewport(node)) return false;
    }
    window.scrollTo(0, document.documentElement.scrollHeight);
    if (!inViewport(miniVisible ? mini : document.querySelector(controls[controls.length - 1]))) return false;
    window.scrollTo(0, 0);
    return true;
  }
  const segRect = seg.getBoundingClientRect();
  const panelRect = panel.getBoundingClientRect();
  if (segRect.top < 0 || panelRect.top < segRect.bottom - 0.5) return false;
  const maxBottom = miniVisible ? mini.getBoundingClientRect().top : innerHeight;
  if (panelRect.bottom > maxBottom + 0.5) return false;
  const inView = (node) => {
    const box = node.getBoundingClientRect();
    return box.width > 0 && box.height > 0 &&
      box.left >= 0 && box.right <= innerWidth &&
      box.top >= panelRect.top - 0.5 && box.bottom <= panelRect.bottom + 0.5 &&
      box.top >= segRect.bottom - 0.5 && box.bottom <= maxBottom + 0.5;
  };
  panel.scrollTop = 0;
  if (document.querySelector(controls[0]).getBoundingClientRect().top < panelRect.top - 0.5) return false;
  for (const selector of controls) {
    const node = document.querySelector(selector);
    if (!node || !node.checkVisibility({ visibilityProperty: true })) return false;
    node.scrollIntoView({ block: "nearest", inline: "nearest" });
    if (!inView(node)) return false;
  }
  panel.scrollTop = panel.scrollHeight;
  if (!inView(document.querySelector(controls[controls.length - 1]))) return false;
  panel.scrollTop = 0;
  return true;
}

const smallMicViewports = [
  { width: 320, height: 256 },
  { width: 640, height: 360 },
  { width: 667, height: 375 },
];

async function checkMicReflow(page, controls, expectMini) {
  for (const viewport of smallMicViewports) {
    await page.setViewportSize(viewport);
    if (!await page.evaluate(micReflows, { controls, expectMini })) throw Error();
  }
}

async function main() {
  const { guest, trusted, code } = JSON.parse(readFileSync(0, "utf8"));
  const browser = await chromium.launch({
    args: ["--use-fake-device-for-media-stream", "--use-fake-ui-for-media-stream", "--host-resolver-rules=MAP openkara.test 127.0.0.1"],
  });
  try {
    const context = await browser.newContext({
      ignoreHTTPSErrors: true,
      viewport: { width: 390, height: 844 },
      hasTouch: true,
    });
    const page = await context.newPage();
    page.setDefaultTimeout(4000);
    step = "pair from the stage and show songs";
    await page.goto(guest);
    await page.locator("#request-open").click();
    await page.getByRole("searchbox").waitFor();
    await page.waitForFunction(() => !location.hash);
    step = "search and add to queue";
    await page.getByRole("searchbox").fill("Song");
    await page.locator("#results").getByText("Song One", { exact: true }).waitFor();
    if (await page.locator("#results button:visible").count() !== 2) throw Error();
    await page.locator("#results button").first().click();
    await page.locator("#request-add").click();
    await page.locator("#results .queued").waitFor();
    step = "hide sources without permission";
    if (await page.locator("#source-chips:visible, #link-hint:visible").count()) throw Error();
    step = "check request-only queue";
    await page.locator('[data-tab="queue"]').click();
    await page.getByRole("region", { name: "Queue", exact: true }).waitFor();
    await page.locator("#queue-list .item").nth(1).waitFor();
    if (await page.locator("#queue-list button:visible, #queue-play:visible, #queue-next:visible").count()) throw Error();
    step = "check request-only now playing";
    await page.locator('[data-tab="now"]').click();
    await page.locator("#request-open").waitFor();
    if (await page.locator('#seek:visible, #play-pause:visible, #next:visible, #sound-open:visible, #volume:visible').count()) throw Error();
    step = "pair Settings remote in a second tab";
    const host = await context.newPage();
    host.setDefaultTimeout(4000);
    await host.goto(trusted);
    await host.locator("#play-pause").waitFor();
    await host.locator("#sound-open").waitFor();
    await host.locator('[data-tab="mic"]').waitFor();
    step = "check lyric ruby and host labels";
    await page.locator("#lyrics-list p.lyric-line.active .word.sung").first().waitFor();
    const guestRubyOk = await page.evaluate(() => {
      const active = document.querySelector("#lyrics-list p.lyric-line.active");
      const past = document.querySelector("#lyrics-list p.lyric-line.past");
      if (!active || !past) return false;
      const rubies = [...active.querySelectorAll("ruby.word")];
      const plainWords = [...active.querySelectorAll("span.word")];
      if (rubies.length !== 2 || plainWords.length !== 1) return false;
      const rubyStyle = getComputedStyle(rubies[0]);
      const rtTexts = rubies.map((node) => node.querySelector("rt.word-roman")?.textContent);
      const glyphTexts = rubies.map((node) => node.querySelector("span.glyph")?.textContent);
      if (rubyStyle.display !== "ruby" || rubyStyle.rubyPosition !== "under") return false;
      if (rtTexts.join(" ") !== "se kai" || glyphTexts.join("") !== "世界") return false;
      if (plainWords[0].querySelector(".word-roman")) return false;
      if (document.querySelectorAll("#lyrics-list .lyric-line:not(.active) .word.sung").length !== 0) return false;
      return true;
    });
    if (!guestRubyOk) throw Error();
    await host.locator("#lyrics-list button.lyric-line").first().waitFor();
    if (await host.locator("#lyrics-list button.lyric-line").first().getAttribute("aria-label") !== "世 界 0 se kai") throw Error();
    step = "reopen guest tab without trusted controls";
    await page.reload();
    await page.locator("#request-open").waitFor();
    if (await page.locator('#next:visible, #sound-open:visible').count()) throw Error();
    step = "grant guest controls";
    process.stdout.write("grant\n");
    await page.locator("#play-pause").waitFor();
    await page.locator("#next").waitFor();
    if (await page.locator("#request-open:visible").count()) throw Error();
    await page.locator('[data-tab="browse"]').click();
    await page.locator("#results button:visible").waitFor();
    await page.locator("#results button:visible").click();
    await page.locator("#request-next").waitFor();
    await page.locator("#request-cancel").click();
    step = "request an online song";
    await page.bringToFront();
    const chip = (name) => page.locator("#source-chips label", { hasText: name });
    await chip("tube name").click();
    step = "browse a source";
    await page.locator("#results .tile").getByText("Top", { exact: true }).waitFor();
    if (await page.locator("#results .tile").count() !== 1) throw Error();
    await page.locator("#results .tile").click();
    await page.locator("#results").getByText("Remote One", { exact: true }).waitFor();
    await page.locator("#playlist-back").click();
    await page.locator("#results .tile").waitFor();
    step = "request a YouTube link";
    await page.getByRole("searchbox").fill("youtu.be/video1");
    await page.locator("#results").getByText("Video One", { exact: true }).waitFor();
    await page.locator("#results button:visible").click();
    await page.locator("#request-add").click();
    await page.locator("#results .queued").waitFor();
    step = "request an online song";
    await page.getByRole("searchbox").fill("Remote");
    await page.locator("#results").getByText("Remote One", { exact: true }).waitFor();
    await page.locator("#results button:visible").first().click();
    const picked = page.waitForRequest("**/guest/api/request");
    await page.locator("#request-add").click();
    const sentRequest = (await picked).postDataJSON();
    if (sentRequest.sourceId !== "tube" || sentRequest.trackId !== "remote1") throw Error();
    await page.locator("#toast").getByText("Preparing “Remote One”", { exact: false }).waitFor();
    await page.locator("#results .badge").waitFor();
    if (await page.locator("#results .item button:visible").count()) throw Error();
    await page.locator("#results .load-more button").waitFor();
    step = "follow progress by tick";
    await page.locator('[data-tab="queue"]').click();
    const row = page.locator("#preparing-list .item");
    await row.locator(".status").waitFor();
    await row.evaluate((node) => { node.marker = true; });
    process.stdout.write("progress\n");
    await row.locator(".status").getByText("40%", { exact: false }).waitFor();
    if (!await row.evaluate((node) => node.marker)) throw Error();
    step = "dismiss a request";
    await row.locator("button").click();
    await page.locator("#preparing").waitFor({ state: "hidden" });
    await page.locator('[data-tab="browse"]').click();
    await chip("Library").click();
    await page.locator("#results .queued").waitFor();
    step = "check guest queue controls";
    await page.locator('[data-tab="queue"]').click();
    await page.locator("#queue-list .item").first().locator("button.more:visible").waitFor();
    step = "reorder from the sheet and by dragging";
    const rows = page.locator("#queue-list .item");
    const moved = () => page.waitForRequest("**/guest/api/queue").then((request) => request.postDataJSON());
    let id = await rows.first().getAttribute("data-id");
    await rows.first().locator("button.more").click();
    let sent = moved();
    await page.locator("#queue-sheet-down").click();
    let body = await sent;
    if (body.action !== "move" || body.id !== id || body.delta !== 1) throw Error();
    if (await rows.nth(1).getAttribute("data-id") !== id) throw Error();
    id = await rows.first().getAttribute("data-id");
    await page.locator("#scrim").waitFor({ state: "hidden" });
    const box = await rows.first().boundingBox();
    await page.mouse.move(box.x + 60, box.y + box.height / 2);
    await page.mouse.down();
    await page.locator("#queue-list .item.dragging").waitFor();
    sent = moved();
    await page.mouse.move(box.x + 60, box.y + box.height * 1.5, { steps: 4 });
    await page.mouse.up();
    body = await sent;
    if (body.action !== "move" || body.id !== id || body.delta !== 1) throw Error();
    step = "check guest transport";
    await page.locator('[data-tab="now"]').click();
    for (const id of ["seek", "play-pause", "next"]) await page.locator("#" + id).waitFor();
    if (await page.locator('#sound-open:visible, #volume:visible').count()) throw Error();
    step = "pause lyric following while the user scrolls";
    const list = page.locator("#lyrics-list");
    const scrollTop = () => list.evaluate((node) => Math.round(node.scrollTop));
    await list.hover();
    await page.mouse.wheel(0, -20000);
    await page.waitForTimeout(500);
    const left = await scrollTop();
    await page.waitForTimeout(2000);
    if (await scrollTop() !== left) throw Error();
    await page.waitForFunction((top) => document.getElementById("lyrics-list").scrollTop > top + 100, left, { polling: 100, timeout: 8000 });
    step = "seek from a lyric line";
    const seek = page.waitForResponse("**/guest/api/player");
    await list.locator("button.lyric-line").nth(5).click();
    const target = (await seek).request().postDataJSON();
    if (target.action !== "seek" || target.ms !== 5000) throw Error();
    // The tap is already in flight when the host revokes control.
    step = "pick a source before the downgrade";
    await page.locator('[data-tab="browse"]').click();
    await page.locator("#source-chips label", { hasText: "tube name" }).click();
    await page.locator("#results").getByText("Remote One", { exact: true }).waitFor();
    await page.locator('[data-tab="now"]').click();
    step = "reject stale guest tap";
    await page.route("**/guest/api/player", async (route) => {
      process.stdout.write("restrict\n");
      await page.waitForFunction(async () => {
        const state = await (await fetch("api/state")).json();
        return state.guestFullControl === false;
      }, null, { polling: 100 });
      await route.continue();
    }, { times: 1 });
    const response = page.waitForResponse("**/guest/api/player");
    await page.locator("#play-pause").click();
    if ((await response).status() !== 403) throw Error();
    step = "downgrade guest";
    await page.locator("#play-pause").waitFor({ state: "hidden" });
    if (await page.locator("#next:visible, #seek:visible").count()) throw Error();
    await page.locator('[data-tab="queue"]').click();
    if (await page.locator("#queue-list button:visible, #queue-play:visible, #queue-next:visible").count()) throw Error();
    if (await page.locator("button.lyric-line").count()) throw Error();
    await host.locator("#volume").waitFor({ state: "attached" });
    step = "request after downgrade";
    await page.locator('[data-tab="browse"]').click();
    await page.locator("#results").getByText("Song Three", { exact: true }).waitFor();
    if (await page.locator("#source-chips:visible").count()) throw Error();
    if (await page.locator("#results button:visible").count() !== 1) throw Error();
    await page.locator("#results button:visible").click();
    await page.locator("#request-add").waitFor();
    if (await page.locator("#request-next:visible").count()) throw Error();
    await page.locator("#request-add").click();
    await page.locator('[data-tab="queue"]').click();
    await page.locator("#queue-list .item").nth(2).waitFor();
    step = "recover guest stream";
    process.stdout.write("grant\n");
    await page.locator('[data-tab="now"]').click();
    await page.locator("#play-pause").waitFor();
    step = "hide controls offline";
    await context.setOffline(true);
    await page.locator("#banner").waitFor();
    const offlineBannerOk = await page.evaluate(() => {
      const banner = document.getElementById("banner");
      const liveAlert = document.getElementById("live-alert");
      const text = banner?.textContent?.trim() || "";
      return !!text &&
        !banner.hasAttribute("role") &&
        liveAlert?.getAttribute("role") === "alert" &&
        liveAlert.getAttribute("aria-live") === "assertive" &&
        liveAlert.getAttribute("aria-atomic") === "true" &&
        liveAlert.textContent === text;
    });
    if (!offlineBannerOk) throw Error();
    if (await page.locator("#play-pause:visible").count()) throw Error();
    await page.locator('[data-tab="queue"]').click();
    if (await page.locator("#queue-list button:visible").count()) throw Error();
    step = "restore controls online";
    await context.setOffline(false);
    await page.locator("#banner").waitFor({ state: "hidden", timeout: 9000 });
    if (await page.evaluate(() => document.getElementById("banner").textContent !== "")) throw Error();
    await page.locator("#queue-list .item").first().locator("button.more:visible").waitFor();
    await page.locator('[data-tab="now"]').click();
    await page.locator("#play-pause").waitFor();
    step = "ask for the microphone on a secure page";
    // Browsers treat a loopback address as secure, unlike a phone's LAN one.
    await page.goto(guest.replace("127.0.0.1", "openkara.test"));
    await page.locator("#play-pause").waitFor();
    await page.locator('[data-tab="mic"]').click();
    await page.locator("#mic-gate-action").click();
    await page.waitForURL(/^https:/);
    step = "scroll the mic panel on small viewports";
    const guestMicControls = ["#mic-toggle", "#mic-gate-action"];
    const trustedMicControls = ["#mic-toggle", "#mic-gain", "#mic-reverb", "#pop-filter"];
    await page.locator("#mic-gate-action").waitFor();
    await page.locator("#mini").waitFor();
    await host.locator('[data-tab="mic"]').click();
    await host.locator("#mic-gain").waitFor();
    await host.locator("#mini").waitFor();
    await checkMicReflow(page, guestMicControls, true);
    await checkMicReflow(host, trustedMicControls, true);
    process.stdout.write("stop playback\n");
    await page.locator("#mini").waitFor({ state: "hidden" });
    await host.locator("#mini").waitFor({ state: "hidden" });
    await checkMicReflow(page, guestMicControls, false);
    await checkMicReflow(host, trustedMicControls, false);
    process.stdout.write("resume playback\n");
    await page.locator("#mini").waitFor();
    await host.locator("#mini").waitFor();
    await page.setViewportSize({ width: 390, height: 844 });
    await host.setViewportSize({ width: 390, height: 844 });
    step = "ask for the microphone on a secure page";
    await page.locator("#mic-name").fill("Alex");
    await page.locator("#mic-gate-action").click();
    await page.locator("#mic-title").getByText("Waiting for the host", { exact: true }).waitFor();
    process.stdout.write("allow microphone\n");
    await page.locator("#mic-toggle:enabled").waitFor();
    await page.locator("#mic-toggle").click();
    await page.locator("#mic-toggle.live").waitFor();
    step = "preserve focus when guest mic closes";
    await page.locator("#mic-toggle").focus();
    process.stdout.write("close microphone\n");
    await page.locator('button[data-tab="mic"]').waitFor({ state: "hidden" });
    await page.locator("#panel-now").waitFor();
    if (!await page.evaluate(() => document.activeElement?.id === "panel-now-heading" || document.activeElement?.dataset?.tab === "now")) throw Error();
    step = "keep focused lyrics clear of scroll masks";
    await host.bringToFront();
    await host.locator('[data-tab="now"]').click();
    await host.locator("#lyrics-list button.lyric-line").first().waitFor();
    const checkFocusedLyricClear = (minTop, minBottom, clearExit) => host.evaluate(({ minTop, minBottom, clearExit }) => {
      const active = document.activeElement;
      if (!active?.matches("button.lyric-line")) return false;
      const list = document.getElementById("lyrics-list");
      const listStyle = getComputedStyle(list);
      const docScroll = listStyle.overflowY === "visible";
      if (docScroll && listStyle.maskImage !== "none") return false;
      const listBox = list.getBoundingClientRect();
      const containerTop = docScroll ? 0 : listBox.top;
      const containerBottom = docScroll ? window.innerHeight : listBox.bottom;
      const rowBox = active.getBoundingClientRect();
      if (rowBox.top < containerTop + minTop - 1) return false;
      if (rowBox.bottom > containerBottom - minBottom + 1) return false;
      if (clearExit) {
        const exitBox = document.getElementById("focus-exit").getBoundingClientRect();
        const overlapsExit = rowBox.left < exitBox.right - 1 && rowBox.right > exitBox.left + 1 &&
          rowBox.top < exitBox.bottom - 1 && rowBox.bottom > exitBox.top + 1;
        if (overlapsExit) return false;
      }
      return true;
    }, { minTop, minBottom, clearExit });
    await host.locator('#lyrics-list button.lyric-line[data-line="60"]').focus();
    for (let i = 0; i < 6; i += 1) {
      await host.keyboard.press("Shift+Tab");
      if (!await checkFocusedLyricClear(56, 56, false)) throw Error();
    }
    await host.locator('#lyrics-list button.lyric-line[data-line="10"]').focus();
    for (let i = 0; i < 6; i += 1) {
      await host.keyboard.press("Tab");
      if (!await checkFocusedLyricClear(56, 56, false)) throw Error();
    }
    await host.locator("#focus-enter").click();
    await host.locator("body.focus").waitFor();
    await host.locator("#focus-exit").focus();
    for (let i = 0; i < 5; i += 1) {
      await host.keyboard.press("Shift+Tab");
      if (!await checkFocusedLyricClear(120, 56, true)) throw Error();
    }
    await host.evaluate(() => {
      const list = document.getElementById("lyrics-list");
      const row = list.querySelector('button.lyric-line[data-line="30"]');
      list.scrollTop = Math.max(0, row.offsetTop - 120);
      row.focus({ preventScroll: true });
    });
    for (let i = 0; i < 5; i += 1) {
      await host.keyboard.press("Shift+Tab");
      if (!await checkFocusedLyricClear(120, 56, true)) throw Error();
    }
    await host.locator("#focus-exit").click();
    await host.locator("body:not(.focus)").waitFor();
    await host.setViewportSize({ width: 667, height: 375 });
    await host.locator("#focus-enter").click();
    await host.locator("body.focus").waitFor();
    await host.evaluate(() => {
      const list = document.getElementById("lyrics-list");
      const row = list.querySelector('button.lyric-line[data-line="30"]');
      window.scrollTo(0, Math.max(0, row.getBoundingClientRect().top + window.scrollY - 24));
      row.focus({ preventScroll: true });
    });
    for (let i = 0; i < 4; i += 1) {
      await host.keyboard.press("Shift+Tab");
      if (!await checkFocusedLyricClear(0, 0, true)) throw Error();
    }
    await host.locator("#focus-exit").click();
    await host.locator("body:not(.focus)").waitFor();
    await host.setViewportSize({ width: 390, height: 844 });
    step = "preserve focus on lyric updates";
    await host.locator('#lyrics-list button.lyric-line[data-line="20"]').focus();
    await host.evaluate(() => fetch("api/lyrics/offset", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-OpenKara-Phone": "1" },
      body: JSON.stringify({ deltaMs: 500 }),
    }));
    await host.waitForFunction(() => document.getElementById("offset-value").textContent === "+0.5s");
    if (!await host.evaluate(() => document.activeElement?.matches('button.lyric-line[data-line="20"]'))) throw Error();
    await host.locator("#roman-toggle").focus();
    process.stdout.write("short lyrics\n");
    await host.locator("#roman-toggle").waitFor({ state: "hidden" });
    if (!await host.evaluate(() => document.activeElement?.id === "sound-open")) throw Error();
    process.stdout.write("restore lyrics\n");
    await host.waitForFunction(() => document.querySelectorAll("#lyrics-list button.lyric-line").length > 10);
    await host.locator('#lyrics-list button.lyric-line[data-line="20"]').focus();
    process.stdout.write("short lyrics\n");
    await host.waitForFunction(() => document.querySelectorAll("#lyrics-list button.lyric-line").length === 3);
    if (!await host.evaluate(() => document.activeElement?.matches('button.lyric-line[data-line="2"]'))) throw Error();
    await host.locator("#focus-enter").click();
    await host.locator("body.focus").waitFor();
    await host.locator('#lyrics-list button.lyric-line[data-line="1"]').focus();
    process.stdout.write("empty lyrics\n");
    await host.locator("#lyrics-list.empty").waitFor();
    if (!await host.evaluate(() => document.activeElement?.id === "focus-exit")) throw Error();
    await host.locator("#focus-exit").click();
    await host.locator("body:not(.focus)").waitFor();
    process.stdout.write("restore lyrics\n");
    await host.waitForFunction(() => document.querySelectorAll("#lyrics-list button.lyric-line").length > 10);
    step = "preserve focus when playback stops";
    for (const check of [
      { focus: async () => { await host.locator("#focus-enter").focus(); }, waitStopped: () => host.locator("#song-row").waitFor({ state: "hidden" }), waitResumed: () => host.locator("#song-row").waitFor(), expect: "panel-now-heading" },
      { focus: async () => { await host.locator('#lyrics-list button.lyric-line[data-line="5"]').focus(); }, waitStopped: () => host.locator("#lyrics-list").waitFor({ state: "hidden" }), waitResumed: () => host.locator("#lyrics-list").waitFor(), expect: "panel-now-heading" },
      { focus: async () => { await host.locator("#play-pause").focus(); }, waitStopped: () => host.locator("#dock").waitFor({ state: "hidden" }), waitResumed: () => host.locator("#dock").waitFor(), expect: "panel-now-heading" },
      { focus: async () => { await host.locator("#focus-enter").click(); await host.locator("body.focus").waitFor(); await host.locator("#focus-exit").focus(); }, waitStopped: () => host.locator("#empty-now").waitFor(), waitResumed: () => host.locator("#song-row").waitFor(), expect: "panel-now-heading" },
      { focus: async () => { await host.locator('[data-tab="queue"]').click(); await host.locator("#queue-play").waitFor(); await host.locator("#queue-play").focus(); }, waitStopped: () => host.locator("#queue-now").waitFor({ state: "hidden" }), waitResumed: () => host.locator("#queue-now").waitFor(), expect: "panel-queue-heading" },
      { focus: async () => { await host.locator('[data-tab="browse"]').click(); await host.locator("#mini-play").waitFor(); await host.locator("#mini-play").focus(); }, waitStopped: () => host.locator("#mini").waitFor({ state: "hidden" }), waitResumed: () => host.locator("#mini").waitFor(), expect: "tab:browse" },
    ]) {
      await check.focus();
      process.stdout.write("stop playback\n");
      await check.waitStopped();
      const actual = await host.evaluate(() => document.activeElement?.id || (document.activeElement?.dataset?.tab ? `tab:${document.activeElement.dataset.tab}` : document.activeElement?.tagName));
      if (actual !== check.expect) throw Error();
      process.stdout.write("resume playback\n");
      await check.waitResumed();
    }
    await host.locator('[data-tab="now"]').click();
    await host.locator("#play-pause").waitFor();
    await context.close();
    // A home-screen icon opens the guest page without the link's token or a cookie.
    step = "connect with the stage code";
    const fresh = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true });
    const phone = await fresh.newPage();
    phone.setDefaultTimeout(4000);
    await phone.goto(guest.split("#")[0]);
    await phone.locator("#code").waitFor();
    if (await phone.locator("#shell:visible").count()) throw Error();
    const initialA11yOk = await phone.evaluate(() => {
      const connect = document.getElementById("connect");
      const code = document.getElementById("code");
      const cells = [...document.querySelectorAll("#code-cells span")];
      const submit = document.getElementById("connect-submit");
      return connect?.tagName === "MAIN" &&
        connect.getAttribute("aria-labelledby") === "connect-title" &&
        cells.length === 4 &&
        cells.every((cell) => cell.getAttribute("aria-hidden") === "true") &&
        code?.getAttribute("aria-required") === "true" &&
        code.getAttribute("aria-invalid") === "false" &&
        !code.hasAttribute("aria-describedby") &&
        submit?.getAttribute("type") === "submit" &&
        document.activeElement === code;
    });
    if (!initialA11yOk) throw Error();
    if (await phone.evaluate(faintText)) throw Error();
    await phone.locator("#code").pressSequentially("12");
    await phone.locator("#connect-submit").click();
    await phone.locator("#connect-error").waitFor();
    const incompleteOk = await phone.evaluate(() => {
      const code = document.getElementById("code");
      const error = document.getElementById("connect-error");
      const icon = error?.querySelector('i[data-icon="alert"]');
      const text = error?.querySelector("span")?.textContent?.trim() || "";
      const liveAlert = document.getElementById("live-alert");
      return code.value === "12" &&
        code.getAttribute("aria-invalid") === "true" &&
        code.getAttribute("aria-describedby") === "connect-error" &&
        !error.hasAttribute("role") &&
        icon?.getAttribute("aria-hidden") === "true" &&
        !!text &&
        liveAlert?.textContent === text &&
        document.activeElement === code;
    });
    if (!incompleteOk) throw Error();
    // Submitting the same invalid code again must clear and reinsert #live-alert.
    const repeatObserved = phone.evaluate(() => new Promise((resolve) => {
      const liveAlert = document.getElementById("live-alert");
      const expected = document.getElementById("connect-error")?.querySelector("span")?.textContent?.trim() || "";
      let sawClear = false;
      const observer = new MutationObserver(() => {
        if (liveAlert.textContent === "") {
          sawClear = true;
        } else if (sawClear && liveAlert.textContent === expected) {
          observer.disconnect();
          resolve(true);
        }
      });
      observer.observe(liveAlert, { childList: true, characterData: true, subtree: true });
      setTimeout(() => { observer.disconnect(); resolve(false); }, 1000);
    }));
    await phone.locator("#connect-submit").click();
    if (!await repeatObserved) throw Error();
    const wrongCode = String((Number(code) + 1) % 10000).padStart(4, "0");
    await phone.locator("#code").fill("");
    await phone.locator("#code").pressSequentially(wrongCode);
    await phone.waitForTimeout(150);
    const beforeSubmitOk = await phone.evaluate((expected) => {
      const code = document.getElementById("code");
      const cells = [...document.querySelectorAll("#code-cells span")];
      const cellsStyle = getComputedStyle(document.getElementById("code-cells"));
      return !document.getElementById("connect").hidden &&
        document.getElementById("shell").hidden &&
        code.value === expected &&
        code.getAttribute("aria-invalid") === "false" &&
        !code.hasAttribute("aria-describedby") &&
        cells[3].classList.contains("active") &&
        cellsStyle.outlineStyle === "solid" &&
        cellsStyle.outlineWidth === "2px";
    }, wrongCode);
    if (!beforeSubmitOk) throw Error();
    await phone.locator("#connect-submit").click();
    await phone.locator("#connect-error").waitFor();
    const wrongOk = await phone.evaluate(() => {
      const code = document.getElementById("code");
      const text = document.getElementById("connect-error")?.querySelector("span")?.textContent?.trim() || "";
      const liveAlert = document.getElementById("live-alert");
      return code.value === "" &&
        code.getAttribute("aria-invalid") === "true" &&
        code.getAttribute("aria-describedby") === "connect-error" &&
        !!text &&
        liveAlert?.textContent === text &&
        document.activeElement === code;
    });
    if (!wrongOk) throw Error();
    let releasePair;
    const pairHeld = new Promise((resolve) => { releasePair = resolve; });
    await phone.route("**/guest/api/pair", async (route) => {
      await pairHeld;
      await route.continue();
    }, { times: 1 });
    await phone.locator("#code").pressSequentially(code);
    await phone.locator("#connect-submit").click();
    await phone.waitForFunction(() => document.getElementById("connect-submit").getAttribute("aria-disabled") === "true");
    await phone.locator("#code").focus();
    const busyFocusOk = await phone.evaluate(() => {
      const cellsStyle = getComputedStyle(document.getElementById("code-cells"));
      return document.getElementById("connect-submit").getAttribute("aria-disabled") === "true" &&
        cellsStyle.outlineStyle === "solid" &&
        cellsStyle.outlineWidth === "2px";
    });
    if (!busyFocusOk) throw Error();
    releasePair();
    await phone.locator(".seg").waitFor();
    await phone.locator("#play-pause").waitFor();
    if (await phone.locator("#connect:visible").count()) throw Error();
    const afterPairOk = await phone.evaluate(() => {
      const active = document.activeElement;
      const currentTab = document.querySelector('.seg button[aria-current="page"]');
      const liveStatus = document.getElementById("live-status")?.textContent || "";
      return active === currentTab &&
        document.getElementById("shell").contains(active) &&
        liveStatus.length > 0;
    });
    if (!afterPairOk) throw Error();
    step = "follow the browser language";
    const chinese = await browser.newContext({ locale: "zh-CN" });
    const translated = await chinese.newPage();
    translated.setDefaultTimeout(4000);
    await translated.goto(guest);
    // The button's own name also has the number of queued songs once they arrive.
    await translated.locator('button[data-tab="queue"] span').getByText("已点", { exact: true }).waitFor();
    await chinese.close();
    step = "fit a small phone";
    const small = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 320, height: 568 }, hasTouch: true, isMobile: true, reducedMotion: "reduce" });
    const pocket = await small.newPage();
    pocket.setDefaultTimeout(4000);
    await pocket.goto(trusted);
    const content = { now: "#play-pause", browse: "#results .item", queue: "#queue-list .item", mic: "#mic-toggle" };
    for (const tab of Object.keys(content)) {
      await pocket.locator(`button[data-tab="${tab}"]`).click();
      await pocket.locator(content[tab]).first().waitFor();
      step = "fit a small phone";
      if (!await pocket.evaluate(fitsScreen)) throw Error();
      step = "read text on a phone";
      if (await pocket.evaluate(faintText)) throw Error();
    }
    step = "leave no hover style after a tap";
    await pocket.locator('button[data-tab="now"]').click();
    step = "check lyric contrast in normal and focus modes";
    await pocket.locator("#lyrics-list .lyric-line.active .word.sung").first().waitFor();
    const checkLyricContrast = () => pocket.waitForFunction(() => {
      const past = document.querySelector("#lyrics-list .lyric-line.past");
      const active = document.querySelector("#lyrics-list .lyric-line.active");
      const upcoming = document.querySelector("#lyrics-list .lyric-line:not(.past):not(.active)");
      if (!past || !active || !upcoming) return false;
      const pastOpacity = Number(getComputedStyle(past).opacity);
      const upcomingOpacity = Number(getComputedStyle(upcoming).opacity);
      const activeOpacity = Number(getComputedStyle(active).opacity);
      const glyphBg = getComputedStyle(active.querySelector(".glyph")).backgroundImage;
      const romanBg = getComputedStyle(active.querySelector(".word-roman")).backgroundImage;
      return Math.abs(pastOpacity - 0.46) < 0.01 &&
        Math.abs(upcomingOpacity - 0.6) < 0.01 &&
        Math.abs(activeOpacity - 1) < 0.01 &&
        glyphBg.includes("rgba(255, 255, 255, 0.5)") &&
        romanBg.includes("rgba(255, 255, 255, 0.5)");
    }, null, { polling: 50 });
    await checkLyricContrast();
    await pocket.locator("#focus-enter").click();
    await pocket.locator("body.focus").waitFor();
    await checkLyricContrast();
    await pocket.locator("#focus-exit").click();
    await pocket.locator("body:not(.focus)").waitFor();
    step = "check lyrics in forced colors";
    const forced = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 390, height: 844 }, reducedMotion: "reduce", forcedColors: "active" });
    try {
      const hc = await forced.newPage();
      hc.setDefaultTimeout(4000);
      await hc.goto(guest);
      await hc.locator("#lyrics-list .lyric-line.active .word.sung").first().waitFor();
      await hc.waitForFunction(() => {
        const probe = (color) => {
          const el = document.createElement("span");
          el.style.color = color;
          document.body.append(el);
          const resolved = getComputedStyle(el).color;
          el.remove();
          return resolved;
        };
        const canvasText = probe("CanvasText");
        const highlight = probe("Highlight");
        const highlightText = probe("HighlightText");
        const past = document.querySelector("#lyrics-list .lyric-line.past");
        const upcoming = document.querySelector("#lyrics-list .lyric-line:not(.past):not(.active)");
        const active = document.querySelector("#lyrics-list .lyric-line.active");
        const sung = active?.querySelector(".word.sung");
        const sungGlyph = sung?.querySelector(".glyph");
        const sungRoman = sung?.querySelector(".word-roman");
        if (!past || !upcoming || !active || !sung || !sungGlyph) return false;
        const pastStyle = getComputedStyle(past);
        const upcomingStyle = getComputedStyle(upcoming);
        const activeStyle = getComputedStyle(active);
        const sungStyle = getComputedStyle(sung);
        const glyphStyle = getComputedStyle(sungGlyph);
        if (pastStyle.opacity !== "1" || pastStyle.color !== canvasText) return false;
        if (upcomingStyle.opacity !== "1" || upcomingStyle.color !== canvasText) return false;
        if (activeStyle.outlineColor !== canvasText || activeStyle.outlineWidth !== "2px" || activeStyle.outlineStyle !== "solid" || upcomingStyle.outlineStyle !== "none") return false;
        if (sungStyle.backgroundColor !== highlight) return false;
        if (glyphStyle.backgroundImage !== "none" || glyphStyle.backgroundColor !== highlight || glyphStyle.color !== highlightText) return false;
        if (!glyphStyle.textDecorationLine.includes("underline")) return false;
        if (sungRoman && (getComputedStyle(sungRoman).backgroundImage !== "none" || getComputedStyle(sungRoman).backgroundColor !== highlight || getComputedStyle(sungRoman).color !== highlightText)) return false;
        const unsungGlyph = active.querySelector(".word:not(.sung) .glyph");
        if (unsungGlyph && (getComputedStyle(unsungGlyph).backgroundImage !== "none" || getComputedStyle(unsungGlyph).color !== canvasText)) return false;
        if (document.querySelectorAll("#lyrics-list .lyric-line:not(.active) .word.sung").length !== 0) return false;
        return true;
      });
    } finally {
      await forced.close();
    }
    step = "leave no hover style after a tap";
    const sound = pocket.locator("#sound-open");
    const background = () => sound.evaluate((node) => getComputedStyle(node).backgroundColor);
    const idle = await background();
    await sound.hover();
    if (!await sound.evaluate((node) => node.matches(":hover")) || await background() !== idle) throw Error();
    step = "fit a sheet on a small phone";
    await sound.click();
    const sheet = pocket.locator(".sheet.open");
    // With reduced motion the sheet is in place as soon as its content shows.
    await sheet.getByText("Timing", { exact: true }).waitFor();
    const bounds = await sheet.boundingBox();
    if (bounds.x < 0 || bounds.y < 0 || bounds.x + bounds.width > 320 || bounds.y + bounds.height > 568) throw Error();
    if (await pocket.evaluate(faintText)) throw Error();
    step = "check control contrast";
    const checkControlContrast = async () => {
      const ok = await pocket.evaluate(() => {
        const parse = (color) => {
          const probe = document.createElement("span");
          probe.style.color = color;
          document.body.append(probe);
          const resolved = getComputedStyle(probe).color;
          probe.remove();
          const [r, g, b, a = 1] = resolved.match(/[\d.]+/g).map(Number);
          return [r, g, b, a];
        };
        const over = ([r, g, b, a], under) => [r, g, b].map((v, i) => v * a + under[i] * (1 - a));
        const luminance = (rgb) => rgb.map((v) => v / 255)
          .map((v) => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4)
          .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);
        const ratio = (a, b) => {
          const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x);
          return (light + 0.05) / (dark + 0.05);
        };
        const root = getComputedStyle(document.documentElement);
        const surface = parse(root.getPropertyValue("--surface").trim());
        const raised = parse(root.getPropertyValue("--raised").trim());
        const segment = parse(root.getPropertyValue("--segment").trim());
        const controlBorder = parse(root.getPropertyValue("--control-border").trim());
        const controlTrack = parse(root.getPropertyValue("--control-track").trim());
        const white = [255, 255, 255];
        if (controlBorder.slice(0, 3).join(",") !== "108,108,117") return false;
        if (controlTrack.slice(0, 3).join(",") !== "108,108,117") return false;
        if (segment.slice(0, 3).join(",") !== "58,58,64") return false;
        // Segmented tabs: border, track, active pill, active & inactive text.
        const seg = document.querySelector(".seg");
        const segStyle = getComputedStyle(seg);
        const segBg = over(parse(segStyle.backgroundColor), surface);
        const segBorder = over(parse(segStyle.borderTopColor), surface);
        const segPill = over(parse(getComputedStyle(seg, "::before").backgroundColor), segBg);
        const activeTab = seg.querySelector("button[aria-current]");
        const inactiveTab = seg.querySelector("button:not([aria-current])");
        if (ratio(segBorder, surface) < 3) return false;
        if (ratio(segPill, segBg) < 3) return false;
        if (ratio(parse(getComputedStyle(activeTab).color), segPill) < 4.5) return false;
        if (ratio(parse(getComputedStyle(inactiveTab).color), segBg) < 4.5) return false;
        // Sound sheet sliders (currently open): #volume on --raised, #vocals on --surface.
        for (const [id, bg] of [["volume", raised], ["vocals", surface], ["accompaniment", surface], ["seek", surface], ["mic-gain", raised], ["mic-reverb", raised]]) {
          const track = over(parse(getComputedStyle(document.getElementById(id)).getPropertyValue("--track").trim()), bg);
          if (ratio(track, bg) < 3 || ratio(white, track) < 3) return false;
        }
        // Progress bars (.line) on --raised and --surface.
        const lineBg = over(parse(getComputedStyle(document.querySelector("#queue-now .line")).backgroundColor), raised);
        if (ratio(lineBg, raised) < 3 || ratio(lineBg, surface) < 3) return false;
        // Fields (.field and .name-field) and outline buttons (.pill.outline).
        for (const selector of ["#panel-browse .field", "#request-sheet .name-field", "#request-next.pill.outline"]) {
          const border = over(parse(getComputedStyle(document.querySelector(selector)).borderTopColor), raised);
          if (ratio(border, raised) < 3 || ratio(border, surface) < 3) return false;
        }
        // Unselected filter chip (.chip span).
        const chipSpan = document.querySelector("#source-chips .chip input:not(:checked) + span");
        if (!chipSpan) return false;
        const chipBorder = over(parse(getComputedStyle(chipSpan).borderTopColor), surface);
        if (ratio(chipBorder, surface) < 3) return false;
        // Switch OFF track (.switch-row input).
        const sw = document.getElementById("pop-filter");
        const wasChecked = sw.checked;
        sw.style.transition = "none";
        sw.checked = false;
        const swBg = over(parse(getComputedStyle(sw).backgroundColor), raised);
        sw.checked = wasChecked;
        sw.style.transition = "";
        if (ratio(swBg, raised) < 3 || ratio(white, swBg) < 3) return false;
        // Dragging item stays on --segment.
        const item = document.querySelector("#queue-list .item");
        item.classList.add("dragging");
        const dragBg = parse(getComputedStyle(item).backgroundColor);
        item.classList.remove("dragging");
        if (dragBg.slice(0, 3).join(",") !== segment.slice(0, 3).join(",")) return false;
        return true;
      });
      if (!ok) throw Error();
    };
    await checkControlContrast();
    step = "check slider accessibility";
    const postOffset = (deltaMs) => pocket.evaluate((delta) => fetch("api/lyrics/offset", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-OpenKara-Phone": "1" },
      body: JSON.stringify({ deltaMs: delta }),
    }), deltaMs);
    const checkSlider = async (id, name, probes, hasDot) => {
      const locator = pocket.getByRole("slider", { name, exact: true });
      if (await locator.count() !== 1 || await locator.getAttribute("id") !== id) throw Error();
      const staticOk = await pocket.evaluate(({ id, name, hasDot }) => {
        const input = document.getElementById(id);
        const container = input?.closest(".slider");
        const head = container?.querySelector(".slider-head");
        const label = head?.querySelector(`label[for="${id}"]`);
        const readout = document.getElementById(`${id}-value`);
        const dot = head?.querySelector(".dot");
        if (!input || !container || container.tagName !== "DIV" || !head || !label || !readout) return false;
        if (input.labels?.length !== 1 || input.labels[0] !== label) return false;
        if (label.textContent.trim() !== name) return false;
        if (readout.getAttribute("aria-hidden") !== "true") return false;
        if (hasDot && dot?.getAttribute("aria-hidden") !== "true") return false;
        const vt = input.getAttribute("aria-valuetext");
        return /^\d+%$/.test(vt) && readout.textContent === vt;
      }, { id, name, hasDot });
      if (!staticOk) throw Error();
      const liveOk = await pocket.evaluate(({ id, probes }) => {
        const input = document.getElementById(id);
        const readout = document.getElementById(`${id}-value`);
        let changed = false;
        const onChange = () => { changed = true; };
        input.addEventListener("change", onChange);
        try {
          for (const { value, text, fill } of probes) {
            input.value = String(value);
            input.dispatchEvent(new Event("input", { bubbles: true }));
            if (changed) return false;
            if (input.getAttribute("aria-valuetext") !== text) return false;
            if (readout.textContent !== text) return false;
            if (input.style.getPropertyValue("--fill-width") !== fill) return false;
          }
          return true;
        } finally {
          input.removeEventListener("change", onChange);
        }
      }, { id, probes });
      if (!liveOk) throw Error();
    };
    const checkSnapshotGuard = async (id, draftValue, draftText, draftFill, serverValue, serverText) => {
      const beforeOffset = await pocket.locator("#offset-value").textContent();
      await pocket.locator(`#${id}`).focus();
      await pocket.evaluate(({ id, draftValue }) => {
        const input = document.getElementById(id);
        input.value = String(draftValue);
        input.dispatchEvent(new Event("input", { bubbles: true }));
      }, { id, draftValue });
      await postOffset(500);
      await pocket.waitForFunction((prev) => document.getElementById("offset-value").textContent !== prev, beforeOffset);
      const preserved = await pocket.evaluate(({ id, draftValue, draftText, draftFill }) => {
        const input = document.getElementById(id);
        const readout = document.getElementById(`${id}-value`);
        return document.activeElement === input &&
          input.value === String(draftValue) &&
          input.getAttribute("aria-valuetext") === draftText &&
          readout.textContent === draftText &&
          input.style.getPropertyValue("--fill-width") === draftFill;
      }, { id, draftValue, draftText, draftFill });
      if (!preserved) throw Error();
      await pocket.evaluate((id) => document.getElementById(id).blur(), id);
      await postOffset(-500);
      await pocket.waitForFunction((prev) => document.getElementById("offset-value").textContent === prev, beforeOffset);
      const synced = await pocket.evaluate(({ id, serverValue, serverText }) => {
        const input = document.getElementById(id);
        const readout = document.getElementById(`${id}-value`);
        return Number(input.value) === serverValue &&
          input.getAttribute("aria-valuetext") === serverText &&
          readout.textContent === serverText;
      }, { id, serverValue, serverText });
      if (!synced) throw Error();
    };
    await checkSlider("volume", "Volume", [{ value: 0.42, text: "42%", fill: "42%" }], false);
    await checkSlider("vocals", "Vocals", [{ value: 0.35, text: "35%", fill: "35%" }], true);
    await checkSlider("accompaniment", "Accompaniment", [{ value: 0.68, text: "68%", fill: "68%" }], true);
    await checkSnapshotGuard("volume", 0.42, "42%", "42%", 0.8, "80%");
    await pocket.locator("#volume").focus();
    await pocket.keyboard.press("ArrowRight");
    if (await pocket.evaluate(() => document.getElementById("volume").getAttribute("aria-valuetext") !== "81%" || document.getElementById("volume-value").textContent !== "81%")) throw Error();
    await pocket.keyboard.press("ArrowLeft");
    await pocket.locator("#sound-done").click();
    await pocket.locator("#scrim").waitFor({ state: "hidden" });
    await pocket.locator('button[data-tab="mic"]').click();
    await pocket.locator("#mic-gain").waitFor();
    await checkSlider("mic-gain", "Mic level", [
      { value: 0, text: "0%", fill: "0%" },
      { value: 2.35, text: "235%", fill: "58.75%" },
      { value: 4, text: "400%", fill: "100%" },
    ], false);
    await checkSlider("mic-reverb", "Reverb", [{ value: 0.65, text: "65%", fill: "65%" }], false);
    await checkSnapshotGuard("mic-gain", 2.35, "235%", "58.75%", 1, "100%");
    await pocket.locator('button[data-tab="now"]').click();
    await pocket.locator("#lyrics-list .lyric-line.active").waitFor();
    step = "reflow short viewports";
    // Portrait baseline at 320x568 stays locked to 100dvh with internal scrolling.
    const portraitOk = await pocket.evaluate(() => {
      const htmlStyle = getComputedStyle(document.documentElement);
      const lyricsStyle = getComputedStyle(document.getElementById("lyrics-list"));
      const shellRect = document.getElementById("shell").getBoundingClientRect();
      return htmlStyle.overflowY === "hidden" &&
        Math.abs(shellRect.height - innerHeight) <= 1 &&
        lyricsStyle.overflowY === "auto" &&
        lyricsStyle.maskImage !== "none";
    });
    if (!portraitOk) throw Error();
    // 320x256 (400% zoom) unlocks document scrolling across all tabs and focus mode.
    await pocket.setViewportSize({ width: 320, height: 256 });
    const shortLyricsOk = await pocket.evaluate(() => {
      const htmlStyle = getComputedStyle(document.documentElement);
      const bodyStyle = getComputedStyle(document.body);
      const lyrics = document.getElementById("lyrics-list");
      const lyricsStyle = getComputedStyle(lyrics);
      const active = lyrics.querySelector(".lyric-line.active");
      if (!active) return false;
      const activeRect = active.getBoundingClientRect();
      return htmlStyle.overflowY === "auto" &&
        bodyStyle.overflowY === "auto" &&
        document.documentElement.scrollWidth <= innerWidth &&
        lyricsStyle.overflowY === "visible" &&
        lyricsStyle.maskImage === "none" &&
        lyrics.getBoundingClientRect().height > 200 &&
        activeRect.top >= -1 && activeRect.bottom <= innerHeight + 1;
    });
    if (!shortLyricsOk) throw Error();
    // Focus mode at 320x256 keeps lyrics unmasked and active line visible.
    await pocket.locator("#focus-enter").click();
    await pocket.locator("body.focus").waitFor();
    const shortFocusOk = await pocket.evaluate(() => {
      const lyrics = document.getElementById("lyrics-list");
      const lyricsStyle = getComputedStyle(lyrics);
      const active = lyrics.querySelector(".lyric-line.active");
      const exitRect = document.getElementById("focus-exit").getBoundingClientRect();
      if (!active) return false;
      const activeRect = active.getBoundingClientRect();
      return document.documentElement.scrollWidth <= innerWidth &&
        lyricsStyle.maskImage === "none" &&
        activeRect.top >= -1 && activeRect.bottom <= innerHeight + 1 &&
        exitRect.top >= 0 && exitRect.bottom <= innerHeight;
    });
    if (!shortFocusOk) throw Error();
    await pocket.locator("#focus-exit").click();
    await pocket.locator("body:not(.focus)").waitFor();
    // Real user wheel scroll moves the document and pauses auto-follow.
    const beforeDocWheel = await pocket.evaluate(() => Math.round(window.scrollY));
    await pocket.mouse.move(160, 128);
    await pocket.mouse.wheel(0, beforeDocWheel > 50 ? -200 : 200);
    await pocket.waitForTimeout(200);
    const afterDocWheel = await pocket.evaluate(() => Math.round(window.scrollY));
    if (afterDocWheel === beforeDocWheel) throw Error();
    // Opening a modal sheet at 320x256 locks background page scroll while keeping the sheet scrollable.
    await pocket.locator("#sound-open").click();
    await pocket.locator("#sound-sheet.open").waitFor();
    const sheetScrollBefore = await pocket.evaluate(() => Math.round(window.scrollY));
    await pocket.mouse.move(8, 8);
    await pocket.mouse.wheel(0, 300);
    await pocket.waitForTimeout(150);
    const shortSheetOk = await pocket.evaluate((beforeY) => {
      const htmlStyle = getComputedStyle(document.documentElement);
      const bodyStyle = getComputedStyle(document.body);
      const sheetEl = document.getElementById("sound-sheet");
      const sheetStyle = getComputedStyle(sheetEl);
      return Math.round(window.scrollY) === beforeY &&
        htmlStyle.overflowY === "hidden" &&
        bodyStyle.overflowY === "hidden" &&
        sheetStyle.overflowY === "auto" &&
        sheetEl.scrollHeight > sheetEl.clientHeight;
    }, sheetScrollBefore);
    if (!shortSheetOk) throw Error();
    await pocket.locator("#sound-done").click();
    await pocket.locator("#scrim").waitFor({ state: "hidden" });
    // Songs and Queue tabs expand naturally at 320x256 with zero horizontal overflow.
    for (const [tab, listId] of [["browse", "results"], ["queue", "queue-list"]]) {
      await pocket.evaluate(() => window.scrollTo(0, 0));
      await pocket.locator(`button[data-tab="${tab}"]`).click();
      await pocket.locator(`#${listId} .item`).first().waitFor();
      const tabOk = await pocket.evaluate((id) => {
        const listEl = document.getElementById(id);
        const item = listEl.querySelector(".item");
        return document.documentElement.scrollWidth <= innerWidth &&
          getComputedStyle(listEl).overflowY === "visible" &&
          listEl.getBoundingClientRect().height >= item.getBoundingClientRect().height &&
          item.getBoundingClientRect().height >= 60;
      }, listId);
      if (!tabOk) throw Error();
    }
    // 667x375 landscape also uses natural document flow with zero horizontal overflow.
    await pocket.setViewportSize({ width: 667, height: 375 });
    const landscapeOk = await pocket.evaluate(() => {
      const listEl = document.getElementById("queue-list");
      return getComputedStyle(document.documentElement).overflowY === "auto" &&
        getComputedStyle(listEl).overflowY === "visible" &&
        document.documentElement.scrollWidth <= innerWidth;
    });
    if (!landscapeOk) throw Error();

    step = "show ended session";
    await fresh.clearCookies();
    await phone.reload();
    await phone.locator("#code").waitFor();
    if (await phone.locator("#connect-title").textContent() !== "This session has ended") throw Error();
  } finally {
    await browser.close();
  }
}

main().catch(() => {
  process.stdout.write(step);
  process.exitCode = 1;
});
