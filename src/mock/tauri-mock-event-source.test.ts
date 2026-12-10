import { describe, expect, test, vi } from "vite-plus/test";
import { createTauriMock } from "./tauri-mock-impl";
import { createTauriMockEventSource } from "./tauri-mock-event-source";
import { DEFAULT_MOCK_DATA } from "@/lib/backend/mock-backend";

describe("createTauriMockEventSource", () => {
  test("forwards mock events and unregisters listeners", async () => {
    const mock = createTauriMock(DEFAULT_MOCK_DATA);
    const source = createTauriMockEventSource(mock.internals);
    const handler = vi.fn();
    const payload = {
      ms: 12,
      transport_generation: 1,
      snapshot: DEFAULT_MOCK_DATA.playbackSnapshot,
    };

    const unlisten = await source.listen("playback-position", handler);
    mock.helpers.emitEvent("playback-position", payload);
    expect(handler).toHaveBeenCalledWith(payload);

    unlisten();
    mock.helpers.emitEvent("playback-position", payload);
    expect(handler).toHaveBeenCalledTimes(1);
  });
});
