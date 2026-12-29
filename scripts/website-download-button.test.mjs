import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { readFile } from "node:fs/promises";
import { createServer } from "node:http";
import { extname, join } from "node:path";
import test from "node:test";
import { chromium } from "playwright-core";

const distRoot = "website/dist";
const contentTypes = {
  ".css": "text/css; charset=utf-8",
  ".html": "text/html; charset=utf-8",
  ".ico": "image/x-icon",
  ".js": "text/javascript; charset=utf-8",
  ".png": "image/png",
  ".svg": "image/svg+xml",
  ".webp": "image/webp",
};

async function startStaticServer() {
  const server = createServer(async (req, res) => {
    let filePath = join(
      distRoot,
      new URL(req.url, "http://127.0.0.1").pathname,
    );
    if (filePath.endsWith("/")) filePath += "index.html";
    try {
      const body = await readFile(filePath);
      res.writeHead(200, {
        "content-type":
          contentTypes[extname(filePath)] ?? "application/octet-stream",
      });
      res.end(body);
    } catch {
      res.writeHead(404).end();
    }
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  return {
    origin: `http://127.0.0.1:${port}`,
    close: () => new Promise((resolve) => server.close(resolve)),
  };
}

async function launchBrowser() {
  if (process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH) {
    return chromium.launch({
      executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH,
      args: ["--no-sandbox"],
    });
  }
  try {
    return await chromium.launch();
  } catch (error) {
    if (existsSync("/usr/bin/google-chrome")) {
      return chromium.launch({
        executablePath: "/usr/bin/google-chrome",
        args: ["--no-sandbox"],
      });
    }
    throw error;
  }
}

async function openMobilePage(browser, origin, initScript) {
  const context = await browser.newContext({
    viewport: { width: 390, height: 844 },
    hasTouch: true,
    isMobile: true,
    locale: "en-US",
  });
  if (initScript) {
    await context.addInitScript(initScript);
  }
  const page = await context.newPage();
  await page.goto(`${origin}/`, { waitUntil: "domcontentloaded" });
  await page.waitForSelector(".hero .actions button.on-phone");
  return { context, page };
}

test("DownloadButton keeps persistent status region and transfers focus on mobile fallback", async (t) => {
  const server = await startStaticServer();
  const browser = await launchBrowser();
  t.after(async () => {
    await browser.close();
    await server.close();
  });

  await t.test(
    "mounts persistent sr-only status regions in both CTA sections without inner aria-live",
    async () => {
      const { context, page } = await openMobilePage(browser, server.origin);
      try {
        for (const section of [".hero", ".closing"]) {
          const info = await page.evaluate((sel) => {
            const actions = document.querySelector(`${sel} .actions`);
            const phoneBtn = actions.querySelector("button.on-phone");
            const computerLink = actions.querySelector("a.on-computer");
            const status = actions.querySelector('[role="status"]');
            const statusStyle = getComputedStyle(status);
            return {
              phoneVisible:
                getComputedStyle(phoneBtn).display !== "none" &&
                phoneBtn.getBoundingClientRect().height > 0,
              computerHidden: getComputedStyle(computerLink).display === "none",
              innerAriaLiveCount: phoneBtn.querySelectorAll("[aria-live]").length,
              statusAriaLive: status.getAttribute("aria-live"),
              statusAriaAtomic: status.getAttribute("aria-atomic"),
              statusText: status.textContent,
              statusPosition: statusStyle.position,
              statusClipPath: statusStyle.clipPath,
            };
          }, section);

          assert.equal(info.phoneVisible, true, `${section} phone button visible`);
          assert.equal(info.computerHidden, true, `${section} desktop link hidden`);
          assert.equal(info.innerAriaLiveCount, 0, `${section} no inner aria-live`);
          assert.equal(info.statusAriaLive, "polite");
          assert.equal(info.statusAriaAtomic, "true");
          assert.equal(info.statusText, "");
          assert.equal(info.statusPosition, "absolute");
          assert.equal(info.statusClipPath, "inset(50%)");
        }
      } finally {
        await context.close();
      }
    },
  );

  await t.test(
    "rejected navigator.share moves focus to fallback link and updates status in place",
    async () => {
      const { context, page } = await openMobilePage(
        browser,
        server.origin,
        () => {
          Object.defineProperty(navigator, "share", {
            configurable: true,
            value: () => Promise.reject(new Error("Share unavailable")),
          });
        },
      );
      try {
        for (const section of [".hero", ".closing"]) {
          await page.evaluate((sel) => {
            const actions = document.querySelector(`${sel} .actions`);
            window.__statusNode = actions.querySelector('[role="status"]');
            actions.querySelector("button.on-phone").focus();
          }, section);

          await page.keyboard.press("Enter");
          await page.waitForSelector(`${section} .actions a.on-phone`);

          const result = await page.evaluate((sel) => {
            const actions = document.querySelector(`${sel} .actions`);
            const fallback = actions.querySelector("a.on-phone");
            const status = actions.querySelector('[role="status"]');
            return {
              focusedFallback: document.activeElement === fallback,
              fallbackText: fallback.textContent,
              fallbackInnerAriaLive:
                fallback.querySelectorAll("[aria-live]").length,
              sameStatusNode: status === window.__statusNode,
              statusText: status.textContent,
            };
          }, section);

          assert.equal(result.focusedFallback, true, `${section} focus moved to fallback link`);
          assert.equal(result.fallbackText, "Copy this download link");
          assert.equal(result.fallbackInnerAriaLive, 0);
          assert.equal(result.sameStatusNode, true, `${section} status node stayed mounted`);
          assert.equal(result.statusText, "Copy this download link");
        }
      } finally {
        await context.close();
      }
    },
  );

  await t.test(
    "AbortError from navigator.share keeps button mounted and focused",
    async () => {
      const { context, page } = await openMobilePage(
        browser,
        server.origin,
        () => {
          Object.defineProperty(navigator, "share", {
            configurable: true,
            value: () =>
              Promise.reject(new DOMException("Dismissed", "AbortError")),
          });
        },
      );
      try {
        await page.evaluate(() => {
          document.querySelector(".hero .actions button.on-phone").focus();
        });
        await page.keyboard.press("Enter");
        await page.waitForTimeout(50);

        const result = await page.evaluate(() => {
          const actions = document.querySelector(".hero .actions");
          const button = actions.querySelector("button.on-phone");
          const fallback = actions.querySelector("a.on-phone");
          const status = actions.querySelector('[role="status"]');
          return {
            hasButton: button !== null,
            hasFallback: fallback !== null,
            focusedButton: document.activeElement === button,
            statusText: status.textContent,
          };
        });

        assert.equal(result.hasButton, true);
        assert.equal(result.hasFallback, false);
        assert.equal(result.focusedButton, true);
        assert.equal(result.statusText, "");
      } finally {
        await context.close();
      }
    },
  );

  await t.test(
    "does not steal focus if user tabs away before async navigator.share rejects",
    async () => {
      const { context, page } = await openMobilePage(
        browser,
        server.origin,
        () => {
          Object.defineProperty(navigator, "share", {
            configurable: true,
            value: () =>
              new Promise((_, reject) => {
                window.__rejectShare = () => reject(new Error("Delayed failure"));
              }),
          });
        },
      );
      try {
        await page.evaluate(() => {
          document.querySelector(".hero .actions button.on-phone").focus();
        });
        await page.keyboard.press("Enter");
        await page.keyboard.press("Tab");

        const activeBeforeReject = await page.evaluate(
          () => document.activeElement?.textContent,
        );
        assert.equal(activeBeforeReject, "Upgrade guide");

        await page.evaluate(() => window.__rejectShare());
        await page.waitForSelector(".hero .actions a.on-phone");

        const result = await page.evaluate(() => {
          const actions = document.querySelector(".hero .actions");
          const fallback = actions.querySelector("a.on-phone");
          const status = actions.querySelector('[role="status"]');
          return {
            activeText: document.activeElement?.textContent,
            focusedFallback: document.activeElement === fallback,
            statusText: status.textContent,
          };
        });

        assert.equal(result.focusedFallback, false);
        assert.equal(result.activeText, "Upgrade guide");
        assert.equal(result.statusText, "Copy this download link");
      } finally {
        await context.close();
      }
    },
  );

  await t.test(
    "rejected navigator.clipboard.writeText moves focus to fallback link and updates status in place",
    async () => {
      const { context, page } = await openMobilePage(
        browser,
        server.origin,
        () => {
          delete Navigator.prototype.share;
          delete navigator.share;
          Object.defineProperty(navigator, "clipboard", {
            configurable: true,
            value: {
              writeText: () => Promise.reject(new Error("Clipboard denied")),
            },
          });
        },
      );
      try {
        await page.evaluate(() => {
          const actions = document.querySelector(".hero .actions");
          window.__statusNode = actions.querySelector('[role="status"]');
          actions.querySelector("button.on-phone").focus();
        });
        await page.keyboard.press("Enter");
        await page.waitForSelector(".hero .actions a.on-phone");

        const result = await page.evaluate(() => {
          const actions = document.querySelector(".hero .actions");
          const fallback = actions.querySelector("a.on-phone");
          const status = actions.querySelector('[role="status"]');
          return {
            focusedFallback: document.activeElement === fallback,
            sameStatusNode: status === window.__statusNode,
            statusText: status.textContent,
          };
        });

        assert.equal(result.focusedFallback, true);
        assert.equal(result.sameStatusNode, true);
        assert.equal(result.statusText, "Copy this download link");
      } finally {
        await context.close();
      }
    },
  );

  await t.test(
    "repeated clipboard copy clears and reapplies persistent status text",
    async () => {
      const { context, page } = await openMobilePage(
        browser,
        server.origin,
        () => {
          delete Navigator.prototype.share;
          delete navigator.share;
          Object.defineProperty(navigator, "clipboard", {
            configurable: true,
            value: {
              writeText: () => Promise.resolve(),
            },
          });
        },
      );
      try {
        await page.evaluate(() => {
          const actions = document.querySelector(".hero .actions");
          const status = actions.querySelector('[role="status"]');
          window.__statusNode = status;
          window.__statusHistory = [];
          const observer = new MutationObserver(() => {
            window.__statusHistory.push(status.textContent);
          });
          observer.observe(status, {
            childList: true,
            characterData: true,
            subtree: true,
          });
          actions.querySelector("button.on-phone").focus();
        });

        await page.keyboard.press("Enter");
        await page.waitForFunction(
          () => window.__statusNode.textContent === "Link copied",
        );

        await page.keyboard.press("Enter");
        await page.waitForFunction(
          () =>
            window.__statusHistory.length >= 3 &&
            window.__statusNode.textContent === "Link copied",
        );

        const result = await page.evaluate(() => ({
          sameStatusNode:
            document.querySelector('.hero .actions [role="status"]') ===
            window.__statusNode,
          history: window.__statusHistory,
          statusText: window.__statusNode.textContent,
        }));

        assert.equal(result.sameStatusNode, true);
        assert.deepEqual(result.history, ["Link copied", "", "Link copied"]);
        assert.equal(result.statusText, "Link copied");
      } finally {
        await context.close();
      }
    },
  );
});
