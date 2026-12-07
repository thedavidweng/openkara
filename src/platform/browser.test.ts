import { describe, expect, test, vi } from "vite-plus/test";
import { createBrowserPlatform } from "./browser";

describe("browserPlatform window events", () => {
  test("delivers in-memory events until unlistened", async () => {
    const platform = createBrowserPlatform();
    const listener = vi.fn();
    const unlisten = await platform.windowEvents.listen<string>(
      "test-event",
      listener,
    );

    await platform.windowEvents.emit("test-event", "first");
    unlisten();
    await platform.windowEvents.emitTo("main", "test-event", "second");

    expect(listener).toHaveBeenCalledOnce();
    expect(listener).toHaveBeenCalledWith("first");
  });
});
