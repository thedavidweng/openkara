// Exercise the embedded phone client over the real HTTPS service. Pairing links
// arrive on stdin only. Never print browser errors, URLs or authentication data.
const { chromium } = require("playwright-core");
const { readFileSync } = require("node:fs");

let step = "open browser";
async function main() {
  const { guest, trusted } = JSON.parse(readFileSync(0, "utf8"));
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
    await page.getByRole("searchbox").waitFor();
    if (new URL(page.url()).hash) throw Error();
    step = "search and add to queue";
    await page.getByRole("searchbox").fill("Song One");
    await page.locator("#results").getByText("Song One", { exact: true }).waitFor();
    if (await page.locator("#results button:visible").count() !== 1) throw Error();
    await page.locator("#results button").first().click();
    step = "check request-only queue";
    await page.locator('[data-tab="queue"]').click();
    await page.locator("#queue-list .queue-row").nth(1).waitFor();
    if (await page.locator("#queue-list button:visible, #mini-play:visible, #mini-next:visible").count()) throw Error();
    step = "check request-only now playing";
    await page.locator('[data-tab="now"]').click();
    if (await page.locator('#seek:visible, #play-pause:visible, #next:visible, #lyrics-offset:visible, #volume:visible, [data-tab="mic"]:visible').count()) throw Error();
    step = "pair Settings remote in a second tab";
    const host = await context.newPage();
    host.setDefaultTimeout(4000);
    await host.goto(trusted);
    await host.locator("#play-pause").waitFor();
    await host.locator('[data-tab="mic"]').waitFor();
    step = "reopen guest tab without trusted controls";
    await page.reload();
    await page.getByRole("searchbox").waitFor();
    if (await page.locator('[data-tab="mic"]:visible, #mini-next:visible').count()) throw Error();
  } finally {
    await browser.close();
  }
}

main().catch(() => {
  process.stdout.write(step);
  process.exitCode = 1;
});
