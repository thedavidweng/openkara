import { beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { tauriPlatform, tauriRuntimeEventSource } from "./index";

const mocks = vi.hoisted(() => ({
  listen: vi.fn(),
  convertFileSrc: vi.fn(),
  audioDir: vi.fn(),
  open: vi.fn(),
  confirm: vi.fn(),
  invoke: vi.fn(),
  isTauri: vi.fn(),
  check: vi.fn(),
  relaunch: vi.fn(),
}));

vi.mock("@tauri-apps/api/core", () => ({
  convertFileSrc: mocks.convertFileSrc,
  invoke: mocks.invoke,
  isTauri: mocks.isTauri,
}));
vi.mock("@tauri-apps/api/event", () => ({ listen: mocks.listen }));
vi.mock("@tauri-apps/api/path", () => ({ audioDir: mocks.audioDir }));
vi.mock("@tauri-apps/plugin-dialog", () => ({
  open: mocks.open,
  confirm: mocks.confirm,
}));
vi.mock("@tauri-apps/plugin-updater", () => ({ check: mocks.check }));
vi.mock("@tauri-apps/plugin-process", () => ({ relaunch: mocks.relaunch }));

beforeEach(() => {
  vi.resetAllMocks();
});

describe("tauriRuntimeEventSource", () => {
  it("unwraps Tauri event payloads and returns its unlistener", async () => {
    const unlisten = vi.fn();
    const handler = vi.fn();
    mocks.listen.mockResolvedValue(unlisten);

    const returnedUnlisten = await tauriRuntimeEventSource.listen(
      "playback-ended",
      handler,
    );
    const callback = mocks.listen.mock.calls[0]?.[1] as
      | ((event: { payload: { song_id: string } }) => void)
      | undefined;
    callback?.({ payload: { song_id: "song-1" } });

    expect(mocks.listen).toHaveBeenCalledWith(
      "playback-ended",
      expect.any(Function),
    );
    expect(handler).toHaveBeenCalledWith({ song_id: "song-1" });
    expect(returnedUnlisten).toBe(unlisten);
  });
});

describe("tauriPlatform", () => {
  it("delegates file URL resolution to Tauri with the requested protocol", () => {
    mocks.convertFileSrc.mockReturnValue("source-art://localhost/key");

    expect(tauriPlatform.resolveFileSrc("key", "source-art")).toBe(
      "source-art://localhost/key",
    );
    expect(mocks.convertFileSrc).toHaveBeenCalledWith("key", "source-art");
  });

  it("delegates dialog capabilities to Tauri", async () => {
    mocks.open.mockResolvedValue("/music");
    mocks.confirm.mockResolvedValue(true);
    mocks.audioDir.mockResolvedValue("/Users/test/Music");

    await expect(
      tauriPlatform.dialogs?.open({ directory: true, title: "Open" }),
    ).resolves.toBe("/music");
    await expect(
      tauriPlatform.dialogs?.confirm("Continue?", { kind: "warning" }),
    ).resolves.toBe(true);
    await expect(tauriPlatform.dialogs?.getAudioDir()).resolves.toBe(
      "/Users/test/Music",
    );
    expect(mocks.open).toHaveBeenCalledWith({
      directory: true,
      title: "Open",
    });
    expect(mocks.confirm).toHaveBeenCalledWith("Continue?", {
      kind: "warning",
    });
  });

  it("delegates updater capabilities to Tauri", async () => {
    const update = { version: "1.2.3" };
    const unlisten = vi.fn();
    const handler = vi.fn();
    mocks.isTauri.mockReturnValue(true);
    mocks.check.mockResolvedValue(update);
    mocks.invoke.mockResolvedValue(true);
    mocks.listen.mockResolvedValue(unlisten);

    expect(tauriPlatform.updater?.isDesktopRuntime()).toBe(true);
    await expect(tauriPlatform.updater?.check()).resolves.toBe(update);
    await expect(tauriPlatform.updater?.isSelfUpdateSupported()).resolves.toBe(
      true,
    );
    const stop = await tauriPlatform.updater?.listenCheckForUpdates(handler);
    const callback = mocks.listen.mock.calls[0]?.[1] as
      | ((event: { payload: string }) => void)
      | undefined;
    callback?.({ payload: "openkara.catalog/channel-v999" });
    await tauriPlatform.updater?.relaunch();

    expect(mocks.check).toHaveBeenCalledOnce();
    expect(mocks.invoke).toHaveBeenCalledWith("self_update_supported");
    expect(mocks.listen).toHaveBeenCalledWith(
      "catalog-upgrade-required",
      expect.any(Function),
    );
    expect(handler).toHaveBeenCalledOnce();
    expect(stop).toBe(unlisten);
    expect(mocks.relaunch).toHaveBeenCalledOnce();
  });
});
