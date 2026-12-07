import { describe, expect, test, vi } from "vite-plus/test";
import { createMockBackend } from "./mock-backend";

async function importFreshDefaultBackend() {
  vi.resetModules();
  return import("./default-backend");
}

describe("defaultBackend", () => {
  test("throws a clear error when no default backend is configured", async () => {
    const { getDefaultBackend } = await importFreshDefaultBackend();

    expect(() => getDefaultBackend()).toThrow(
      "No default Backend configured. Call setDefaultBackend(...) at host startup or pass a Backend explicitly.",
    );
  });

  test("delegates namespace and extracted method calls at call time", async () => {
    const module = await importFreshDefaultBackend();
    const first = createMockBackend();
    const second = createMockBackend();
    const firstGetSettings = vi.spyOn(first.settings, "getSettings");
    const secondGetSettings = vi.spyOn(second.settings, "getSettings");

    const settings = module.defaultBackend.settings;
    const extractedGetSettings = module.defaultBackend.settings.getSettings;

    module.setDefaultBackend(first);
    expect(module.getDefaultBackend()).toBe(first);
    await settings.getSettings();
    await extractedGetSettings();
    expect(firstGetSettings).toHaveBeenCalledTimes(2);
    expect(secondGetSettings).not.toHaveBeenCalled();

    module.setDefaultBackend(second);
    await extractedGetSettings();
    expect(secondGetSettings).toHaveBeenCalledTimes(1);
  });

  test("keeps extracted method references stable", async () => {
    const module = await importFreshDefaultBackend();

    expect(module.defaultBackend.settings.getSettings).toBe(
      module.defaultBackend.settings.getSettings,
    );
    expect(module.defaultBackend.lyrics.fetchLyrics).toBe(
      module.defaultBackend.lyrics.fetchLyrics,
    );
  });
});
