import { invoke } from "@tauri-apps/api/core";
import type { InvokeCommand } from "@/lib/backend/types";

export type { InvokeCommand };

export const tauriInvoke: InvokeCommand = <T>(
  command: string,
  args?: Record<string, unknown>,
): Promise<T> =>
  args === undefined ? invoke<T>(command) : invoke<T>(command, args);
