import {
  render,
  type RenderOptions,
  type RenderResult,
} from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import {
  browserPlatform,
  PlatformProvider,
  type PlatformHost,
  type PlatformWindow,
} from "@/platform";

export function createTestPlatform(
  overrides: Partial<PlatformHost> = {},
): PlatformHost {
  return { ...browserPlatform, ...overrides };
}

export function withPlatform(platform: PlatformHost) {
  return function PlatformWrapper({ children }: { children: ReactNode }) {
    return <PlatformProvider platform={platform}>{children}</PlatformProvider>;
  };
}

export function renderWithPlatform(
  ui: ReactElement,
  platform: PlatformHost,
  options?: Omit<RenderOptions, "wrapper">,
): RenderResult {
  return render(ui, { ...options, wrapper: withPlatform(platform) });
}

export function createTestPlatformWindow(
  overrides: Partial<PlatformWindow> = {},
): PlatformWindow {
  return {
    getLabel: () => "main",
    setTheme: async () => {},
    isFullscreen: async () => false,
    setFullscreen: async () => {},
    onDragDropEvent: async () => () => {},
    hasFullscreenPlayerWindow: async () => false,
    openFullscreenPlayer: async () => {},
    closeFullscreenPlayer: async () => {},
    getMonitors: async () => [],
    startDragging: async () => {},
    startResizeDragging: async () => {},
    minimize: async () => {},
    toggleMaximize: async () => {},
    close: async () => {},
    isMaximized: async () => false,
    onResized: async () => () => {},
    createWindowMenu: async () => ({
      open: async () => {},
      destroy: async () => {},
    }),
    ...overrides,
  };
}
