import { convertFileSrc } from "@tauri-apps/api/core";
import { audioDir } from "@tauri-apps/api/path";
import { confirm, open } from "@tauri-apps/plugin-dialog";
import type { PlatformHost } from "../types";
import { tauriRuntimeEventSource } from "./event-source";
import { tauriUpdater } from "./updater";

export function createTauriPlatform(): PlatformHost {
  return {
    events: tauriRuntimeEventSource,
    resolveFileSrc: (filePath, protocol) => convertFileSrc(filePath, protocol),
    dialogs: {
      open: async (options) =>
        (await open(options)) as string | string[] | null,
      confirm: (message, options) => confirm(message, options),
      getAudioDir: () => audioDir(),
    },
    updater: tauriUpdater,
  };
}

export const tauriPlatform = createTauriPlatform();
