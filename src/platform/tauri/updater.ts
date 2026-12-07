import { invoke, isTauri } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import { relaunch } from "@tauri-apps/plugin-process";
import { check } from "@tauri-apps/plugin-updater";
import type { PlatformUpdater } from "../types";

export const tauriUpdater: PlatformUpdater = {
  isDesktopRuntime: () => isTauri(),
  check: () => check(),
  relaunch: () => relaunch(),
  listenCheckForUpdates: (handler) =>
    listen<string>("catalog-upgrade-required", () => handler()),
  isSelfUpdateSupported: () => invoke<boolean>("self_update_supported"),
};
