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
  resolveFileSrc(filePath: string, protocol?: string): string;
  dialogs: PlatformDialogs | null;
  updater: PlatformUpdater | null;
}
