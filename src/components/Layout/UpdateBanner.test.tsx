// @vitest-environment jsdom

import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
} from "@testing-library/react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  test,
  vi,
} from "vite-plus/test";
import type { PlatformUpdateDownloadEvent, PlatformUpdater } from "@/platform";
import { createTestPlatform, renderWithPlatform } from "@/test-utils/platform";
import { UpdateBanner } from "./UpdateBanner";

const {
  mockIsDesktopRuntime,
  mockCheck,
  mockRelaunch,
  mockDownloadAndInstall,
  mockListenCheckForUpdates,
  mockIsSelfUpdateSupported,
} = vi.hoisted(() => ({
  mockIsDesktopRuntime: vi.fn(),
  mockCheck: vi.fn(),
  mockRelaunch: vi.fn(),
  mockDownloadAndInstall: vi.fn(),
  mockListenCheckForUpdates: vi.fn(),
  mockIsSelfUpdateSupported: vi.fn(),
}));

vi.mock("react-i18next", () => ({
  useTranslation: () => ({ t: (key: string) => key }),
  initReactI18next: { type: "3rdParty", init: () => {} },
}));

const updater: PlatformUpdater = {
  isDesktopRuntime: mockIsDesktopRuntime,
  check: mockCheck,
  relaunch: mockRelaunch,
  listenCheckForUpdates: mockListenCheckForUpdates,
  isSelfUpdateSupported: mockIsSelfUpdateSupported,
};
const platform = createTestPlatform({ updater });

function renderBanner(host = platform) {
  return renderWithPlatform(<UpdateBanner />, host);
}

function updateAvailable(version = "1.2.3") {
  return { version, downloadAndInstall: mockDownloadAndInstall };
}

async function flushCheck() {
  await waitFor(() => expect(mockCheck).toHaveBeenCalled());
  await Promise.resolve();
}

describe("UpdateBanner", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mockIsDesktopRuntime.mockReturnValue(true);
    mockIsSelfUpdateSupported.mockResolvedValue(true);
    mockRelaunch.mockResolvedValue(undefined);
    mockDownloadAndInstall.mockResolvedValue(undefined);
    mockListenCheckForUpdates.mockResolvedValue(() => {});
  });

  afterEach(cleanup);

  test("renders the available banner when an update is found", async () => {
    mockCheck.mockResolvedValue(updateAvailable());
    renderBanner();

    expect(await screen.findByText("updater.available")).toBeTruthy();
    expect(screen.getByRole("button", { name: "updater.update" })).toBeTruthy();
  });

  test("guides an unsupported catalog to the app updater", async () => {
    mockCheck.mockResolvedValue(updateAvailable());
    renderBanner();
    await screen.findByText("updater.available");
    const listener = mockListenCheckForUpdates.mock.calls[0]?.[0] as
      | (() => void)
      | undefined;
    expect(listener).toBeDefined();
    await act(async () => listener?.());
    expect(screen.getByText("updater.catalogUpgradeRequired")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "updater.update" }));
    expect(mockDownloadAndInstall).toHaveBeenCalledOnce();
  });

  test("shows manual update guidance when a required update cannot be checked", async () => {
    mockIsSelfUpdateSupported.mockResolvedValue(false);
    renderBanner();
    await waitFor(() => expect(mockListenCheckForUpdates).toHaveBeenCalled());
    const listener = mockListenCheckForUpdates.mock.calls[0]?.[0] as
      | (() => void)
      | undefined;
    await act(async () => listener?.());
    fireEvent.click(
      screen.getByRole("button", { name: "settings.runtime.checkButton" }),
    );
    expect(await screen.findByText("updater.failed")).toBeTruthy();
    expect(screen.getByRole("alert")).toBeTruthy();
    expect(screen.getByText("updater.catalogUpgradeRequired")).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "settings.runtime.checkButton" }),
    );
    expect(screen.getByRole("alert").textContent).toContain(
      "updater.catalogUpgradeRequired",
    );
  });

  test("renders nothing when there is no update", async () => {
    mockCheck.mockResolvedValue(null);
    const { container } = renderBanner();

    await flushCheck();
    expect(container.firstChild).toBeNull();
  });

  test("stays silent and does not crash when the check rejects", async () => {
    mockCheck.mockRejectedValue(new Error("offline"));
    const { container } = renderBanner();

    await flushCheck();
    expect(container.firstChild).toBeNull();
  });

  test("stays silent and never checks on a non-updatable install", async () => {
    mockIsSelfUpdateSupported.mockResolvedValue(false);
    mockCheck.mockResolvedValue(updateAvailable());
    const { container } = renderBanner();

    await waitFor(() => expect(mockIsSelfUpdateSupported).toHaveBeenCalled());
    await Promise.resolve();
    expect(mockCheck).not.toHaveBeenCalled();
    expect(container.firstChild).toBeNull();
  });

  test("renders nothing when the host has no updater", () => {
    const { container } = renderBanner(createTestPlatform());

    expect(container.firstChild).toBeNull();
    expect(mockIsSelfUpdateSupported).not.toHaveBeenCalled();
    expect(mockListenCheckForUpdates).not.toHaveBeenCalled();
  });

  test("can be dismissed, hiding the banner", async () => {
    mockCheck.mockResolvedValue(updateAvailable());
    const { container } = renderBanner();

    await screen.findByText("updater.available");
    fireEvent.click(screen.getByLabelText("common.close"));
    expect(container.firstChild).toBeNull();
  });

  test("install flow downloads, then offers a restart that relaunches", async () => {
    mockCheck.mockResolvedValue(updateAvailable());
    renderBanner();

    await screen.findByText("updater.available");
    fireEvent.click(screen.getByRole("button", { name: "updater.update" }));

    expect(mockDownloadAndInstall).toHaveBeenCalledOnce();

    fireEvent.click(
      await screen.findByRole("button", { name: "updater.restart" }),
    );
    await waitFor(() => expect(mockRelaunch).toHaveBeenCalledOnce());
  });

  test("reports download progress and reaches the restart state", async () => {
    const events: PlatformUpdateDownloadEvent[] = [
      { event: "Started", data: { contentLength: 100 } },
      { event: "Progress", data: { chunkLength: 40 } },
      { event: "Progress", data: { chunkLength: 60 } },
      { event: "Finished" },
    ];
    mockDownloadAndInstall.mockImplementation(
      async (onEvent?: (event: PlatformUpdateDownloadEvent) => void) => {
        for (const event of events) onEvent?.(event);
      },
    );
    mockCheck.mockResolvedValue(updateAvailable());
    renderBanner();

    await screen.findByText("updater.available");
    fireEvent.click(screen.getByRole("button", { name: "updater.update" }));

    expect(
      await screen.findByRole("button", { name: "updater.restart" }),
    ).toBeTruthy();
  });

  test("shows a dismissible failure message when install throws", async () => {
    mockDownloadAndInstall.mockRejectedValue(new Error("bad signature"));
    mockCheck.mockResolvedValue(updateAvailable());
    const { container } = renderBanner();

    await screen.findByText("updater.available");
    fireEvent.click(screen.getByRole("button", { name: "updater.update" }));

    expect(await screen.findByText("updater.failed")).toBeTruthy();
    fireEvent.click(screen.getByLabelText("common.close"));
    expect(container.firstChild).toBeNull();
  });
});
