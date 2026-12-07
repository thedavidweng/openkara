import { tauriInvoke } from "@/lib/tauri/invoke";
import type { Backend, InvokeCommand } from "./types";
import { createRpcBackend } from "./rpc-backend";

export function createTauriBackend(invoke: InvokeCommand): Backend {
  return createRpcBackend(invoke);
}

export const tauriBackend: Backend = createRpcBackend(tauriInvoke);
