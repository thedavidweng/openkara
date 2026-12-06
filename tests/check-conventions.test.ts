import { execFileSync } from "node:child_process";
import { expect, test } from "vite-plus/test";

test("scripts/check-conventions.mjs exits 0 on a clean tree", () => {
  expect(() =>
    execFileSync("node", ["scripts/check-conventions.mjs"], {
      encoding: "utf8",
    }),
  ).not.toThrow();
});
