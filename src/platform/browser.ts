import type { PlatformHost, PlatformWindowEvents } from "./types";

const noOpEvents: PlatformHost["events"] = {
  listen: async () => () => {},
};

function createInMemoryWindowEvents(): PlatformWindowEvents {
  const listeners = new Map<string, Set<(payload: unknown) => void>>();

  const emitToListeners = (event: string, payload: unknown) => {
    for (const listener of listeners.get(event) ?? []) {
      listener(payload);
    }
  };

  return {
    listen: async (event, handler) => {
      const eventListeners = listeners.get(event) ?? new Set();
      eventListeners.add(handler as (payload: unknown) => void);
      listeners.set(event, eventListeners);
      return () => {
        eventListeners.delete(handler as (payload: unknown) => void);
        if (eventListeners.size === 0) {
          listeners.delete(event);
        }
      };
    },
    emit: async (event, payload) => emitToListeners(event, payload),
    emitTo: async (_target, event, payload) => emitToListeners(event, payload),
  };
}

export function createBrowserPlatform(): PlatformHost {
  return {
    events: noOpEvents,
    windowEvents: createInMemoryWindowEvents(),
    resolveFileSrc: (filePath) => filePath,
    dialogs: null,
    updater: null,
    window: null,
    notifications: null,
    contextMenu: null,
  };
}

export const browserPlatform = createBrowserPlatform();
