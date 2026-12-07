import type { PlatformHost } from "./types";

const noOpEvents: PlatformHost["events"] = {
  listen: async () => () => {},
};

export function createBrowserPlatform(): PlatformHost {
  return {
    events: noOpEvents,
    resolveFileSrc: (filePath) => filePath,
    dialogs: null,
    updater: null,
  };
}

export const browserPlatform = createBrowserPlatform();
