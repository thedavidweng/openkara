import { convertFileSrc } from "@tauri-apps/api/core";
import {
  emit as tauriEmit,
  emitTo as tauriEmitTo,
  listen as tauriListen,
} from "@tauri-apps/api/event";
import { LogicalPosition } from "@tauri-apps/api/dpi";
import { audioDir } from "@tauri-apps/api/path";
import { getCurrentWebviewWindow } from "@tauri-apps/api/webviewWindow";
import { getCurrentWindow } from "@tauri-apps/api/window";
import { confirm, open } from "@tauri-apps/plugin-dialog";
import {
  closeFullscreenPlayer,
  getMonitors,
  hasFullscreenPlayerWindow,
  openFullscreenPlayer,
} from "@/lib/fullscreen-player";
import { showNativeContextMenu } from "@/lib/native-context-menu";
import { notifyWhenUnfocused } from "@/lib/notifications";
import {
  createDesktopTitlebarMenus,
  destroyDesktopTitlebarMenus,
} from "@/runtime/window-shell-runtime";
import type { PlatformHost } from "../types";
import { tauriRuntimeEventSource } from "./event-source";
import { tauriUpdater } from "./updater";

export function createTauriPlatform(): PlatformHost {
  return {
    events: tauriRuntimeEventSource,
    windowEvents: {
      listen: <T>(event: string, handler: (payload: T) => void) =>
        tauriListen<T>(event, (event) => handler(event.payload)),
      emit: (event, payload) => tauriEmit(event, payload),
      emitTo: (target, event, payload) => tauriEmitTo(target, event, payload),
    },
    resolveFileSrc: (filePath, protocol) => convertFileSrc(filePath, protocol),
    dialogs: {
      open: async (options) =>
        (await open(options)) as string | string[] | null,
      confirm: (message, options) => confirm(message, options),
      getAudioDir: () => audioDir(),
    },
    updater: tauriUpdater,
    window: {
      getLabel: () => getCurrentWindow().label,
      setTheme: (theme) => getCurrentWindow().setTheme(theme),
      isFullscreen: () => getCurrentWindow().isFullscreen(),
      setFullscreen: (fullscreen) =>
        getCurrentWindow().setFullscreen(fullscreen),
      onDragDropEvent: async (handler) =>
        getCurrentWebviewWindow().onDragDropEvent((event) =>
          handler(event.payload),
        ),
      hasFullscreenPlayerWindow,
      openFullscreenPlayer,
      closeFullscreenPlayer,
      getMonitors,
      startDragging: () => getCurrentWindow().startDragging(),
      startResizeDragging: (direction) =>
        getCurrentWindow().startResizeDragging(direction),
      minimize: () => getCurrentWindow().minimize(),
      toggleMaximize: () => getCurrentWindow().toggleMaximize(),
      close: () => getCurrentWindow().close(),
      isMaximized: () => getCurrentWindow().isMaximized(),
      onResized: (handler) => getCurrentWindow().onResized(() => handler()),
      createWindowMenu: async (options) => {
        const menus = await createDesktopTitlebarMenus(options);
        return {
          open: (key, position) =>
            menus[key].popup(
              new LogicalPosition(
                Math.round(position.x),
                Math.round(position.y),
              ),
            ),
          destroy: () => destroyDesktopTitlebarMenus(menus),
        };
      },
    },
    notifications: { notifyWhenUnfocused },
    contextMenu: {
      show: (items, position) =>
        showNativeContextMenu(items, position.x, position.y),
    },
  };
}

export const tauriPlatform = createTauriPlatform();
