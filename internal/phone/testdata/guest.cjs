// Exercise the embedded phone client over the real HTTPS service. Pairing links
// arrive on stdin only. Never print browser errors, URLs or authentication data.
const { chromium } = require("playwright-core");
const { readFileSync } = require("node:fs");

let step = "open browser";
async function main() {
  const { guest, trusted, code } = JSON.parse(readFileSync(0, "utf8"));
  const browser = await chromium.launch({ executablePath: process.env.OPENKARA_TEST_CHROMIUM });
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
    if (new URL(page.url()).hash) throw Error();
    step = "search and add to queue";
    await page.getByRole("searchbox").fill("Song");
    await page.locator("#results").getByText("Song One", { exact: true }).waitFor();
    if (await page.locator("#results button:visible").count() !== 2) throw Error();
    await page.locator("#results button").first().click();
    await page.locator("#request-add").click();
    await page.locator("#results .queued").waitFor();
    step = "check request-only queue";
    await page.locator('[data-tab="queue"]').click();
    await page.locator("#queue-list .item").nth(1).waitFor();
    if (await page.locator("#queue-list button:visible, #queue-play:visible, #queue-next:visible").count()) throw Error();
    step = "check request-only now playing";
    await page.locator('[data-tab="now"]').click();
    await page.locator("#request-open").waitFor();
    if (await page.locator('#seek:visible, #play-pause:visible, #next:visible, #sound-open:visible, #volume:visible, [data-tab="mic"]:visible').count()) throw Error();
    step = "pair Settings remote in a second tab";
    const host = await context.newPage();
    host.setDefaultTimeout(4000);
    await host.goto(trusted);
    await host.locator("#play-pause").waitFor();
    await host.locator("#sound-open").waitFor();
    await host.locator('[data-tab="mic"]').waitFor();
    step = "reopen guest tab without trusted controls";
    await page.reload();
    await page.locator("#request-open").waitFor();
    if (await page.locator('[data-tab="mic"]:visible, #next:visible, #sound-open:visible').count()) throw Error();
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
    if (await page.locator('[data-tab="mic"]:visible').count()) throw Error();
    step = "check guest queue controls";
    await page.bringToFront();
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
    if (await page.locator('#sound-open:visible, #volume:visible, [data-tab="mic"]:visible').count()) throw Error();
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
    if (await page.locator("#play-pause:visible").count()) throw Error();
    await page.locator('[data-tab="queue"]').click();
    if (await page.locator("#queue-list button:visible").count()) throw Error();
    step = "restore controls online";
    await context.setOffline(false);
    await page.locator("#banner").waitFor({ state: "hidden", timeout: 9000 });
    await page.locator("#queue-list .item").first().locator("button.more:visible").waitFor();
    await page.locator('[data-tab="now"]').click();
    await page.locator("#play-pause").waitFor();
    // A home-screen icon opens the guest page without the link's token or a cookie.
    step = "connect with the stage code";
    const fresh = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true });
    const phone = await fresh.newPage();
    phone.setDefaultTimeout(4000);
    await phone.goto(guest.split("#")[0]);
    await phone.locator("#code").waitFor();
    if (await phone.locator("#shell:visible").count()) throw Error();
    await phone.locator("#code").pressSequentially(String((Number(code) + 1) % 10000).padStart(4, "0"));
    await phone.locator("#connect-error").waitFor();
    if (await phone.locator("#code").inputValue()) throw Error();
    await phone.locator("#code").pressSequentially(code);
    await phone.locator(".seg").waitFor();
    await phone.locator("#play-pause").waitFor();
    if (await phone.locator("#connect:visible").count()) throw Error();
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
