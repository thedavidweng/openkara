import type { RuntimeEventSource } from "@/runtime/event-source";

export interface OpenDialogOptions {
  title?: string;
  filters?: { name: string; extensions: string[] }[];
  defaultPath?: string;
  multiple?: boolean;
  directory?: boolean;
  recursive?: boolean;
  canCreateDirectories?: boolean;
}

export interface ConfirmDialogOptions {
  title?: string;
  kind?: "info" | "warning" | "error";
  okLabel?: string;
  cancelLabel?: string;
}

export interface PlatformDialogs {
  open(options?: OpenDialogOptions): Promise<string | string[] | null>;
  confirm(message: string, options?: ConfirmDialogOptions): Promise<boolean>;
  getAudioDir(): Promise<string | null>;
}

export interface PlatformWindowEvents {
  listen<T>(event: string, handler: (payload: T) => void): Promise<() => void>;
  emit(event: string, payload?: unknown): Promise<void>;
  emitTo(target: string, event: string, payload?: unknown): Promise<void>;
}

export interface PlatformMonitorInfo {
  name: string | null;
  position: { x: number; y: number };
  size: { width: number; height: number };
  scaleFactor: number;
}

export type PlatformFileDropEvent =
  | { type: "enter"; paths: string[] }
  | { type: "over" }
  | { type: "drop"; paths: string[] }
  | { type: "leave" };

export interface PlatformPoint {
  x: number;
  y: number;
}

export type WindowResizeDirection =
  | "East"
  | "North"
  | "NorthEast"
  | "NorthWest"
  | "South"
  | "SouthEast"
  | "SouthWest"
  | "West";

export type DesktopWindowMenuKey = "edit" | "file" | "help" | "window";

export interface DesktopWindowMenuLabels {
  about: string;
  closeWindow: string;
  copy: string;
  cut: string;
  edit: string;
  file: string;
  help: string;
  import: string;
  maximize: string;
  minimize: string;
  paste: string;
  redo: string;
  selectAll: string;
  settings: string;
  undo: string;
  window: string;
}

export interface DesktopWindowMenuActions {
  importFiles(): void | Promise<void>;
  openSettings(): void | Promise<void>;
}

export interface CreateWindowMenuOptions {
  actions: DesktopWindowMenuActions;
  labels: DesktopWindowMenuLabels;
}

export interface PlatformWindowMenu {
  open(key: DesktopWindowMenuKey, position: PlatformPoint): Promise<void>;
  destroy(): Promise<void>;
}

export interface PlatformWindow {
  getLabel(): string;
  setTheme(theme: "light" | "dark" | null): Promise<void>;
  isFullscreen(): Promise<boolean>;
  setFullscreen(fullscreen: boolean): Promise<void>;
  onDragDropEvent(
    handler: (payload: PlatformFileDropEvent) => void,
  ): Promise<() => void>;
  hasFullscreenPlayerWindow(): Promise<boolean>;
  openFullscreenPlayer(monitorIndex?: number): Promise<void>;
  closeFullscreenPlayer(): Promise<void>;
  getMonitors(): Promise<PlatformMonitorInfo[]>;
  startDragging(): Promise<void>;
  startResizeDragging(direction: WindowResizeDirection): Promise<void>;
  minimize(): Promise<void>;
  toggleMaximize(): Promise<void>;
  close(): Promise<void>;
  isMaximized(): Promise<boolean>;
  onResized(handler: () => void): Promise<() => void>;
  createWindowMenu(
    options: CreateWindowMenuOptions,
  ): Promise<PlatformWindowMenu>;
}

export interface PlatformNotifications {
  notifyWhenUnfocused(title: string, body: string): Promise<void>;
}

export interface NativeContextMenuItem {
  label: string;
  children?: NativeContextMenuItem[];
  onClick?: () => void;
  indicator?: "checked" | "mixed" | null;
  disabled?: boolean;
}

export interface PlatformContextMenu {
  show(items: NativeContextMenuItem[], position: PlatformPoint): Promise<void>;
}

export type PlatformUpdateDownloadEvent =
  | { event: "Started"; data: { contentLength?: number } }
  | { event: "Progress"; data: { chunkLength: number } }
  | { event: "Finished" };

export interface PlatformUpdateHandle {
  version: string;
  downloadAndInstall(
    onEvent?: (event: PlatformUpdateDownloadEvent) => void,
  ): Promise<void>;
}

export interface PlatformUpdater {
  isDesktopRuntime(): boolean;
  check(): Promise<PlatformUpdateHandle | null>;
  relaunch(): Promise<void>;
  listenCheckForUpdates(handler: () => void): Promise<() => void>;
  isSelfUpdateSupported(): Promise<boolean>;
}

export interface PlatformHost {
  events: RuntimeEventSource;
  windowEvents: PlatformWindowEvents;
  resolveFileSrc(filePath: string, protocol?: string): string;
  dialogs: PlatformDialogs | null;
  updater: PlatformUpdater | null;
  window: PlatformWindow | null;
  notifications: PlatformNotifications | null;
  contextMenu: PlatformContextMenu | null;
}
