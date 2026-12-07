import type {
  RuntimeEventHandler,
  RuntimeEventMap,
  RuntimeEventName,
  RuntimeEventSource,
} from "@/runtime/event-source";
import type { TauriMockResult } from "./tauri-mock-impl";

type MockInternals = TauriMockResult["internals"];

export function createTauriMockEventSource(
  internals: MockInternals,
): RuntimeEventSource {
  return {
    listen: async <Event extends RuntimeEventName>(
      event: Event,
      handler: RuntimeEventHandler<Event>,
    ) => {
      const callbackId = internals.transformCallback((received) => {
        handler((received as { payload: RuntimeEventMap[Event] }).payload);
      });
      const eventId = await internals.invoke<number>("plugin:event|listen", {
        event,
        handler: callbackId,
      });

      return () => {
        internals.unregisterCallback(callbackId);
        void internals.invoke("plugin:event|unlisten", { event, eventId });
      };
    },
  };
}
