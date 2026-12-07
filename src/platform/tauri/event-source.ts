import { listen } from "@tauri-apps/api/event";
import type {
  RuntimeEventMap,
  RuntimeEventSource,
} from "@/runtime/event-source";

export const tauriRuntimeEventSource: RuntimeEventSource = {
  listen: (event, handler) =>
    listen<RuntimeEventMap[typeof event]>(event, (received) =>
      handler(received.payload),
    ),
};
