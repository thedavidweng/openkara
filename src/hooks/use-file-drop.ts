import { useEffect } from "react";
import { getDefaultPlatform } from "@/platform";
import { useLibraryStore } from "@/stores/library-store";

export function useFileDrop(enabled = true): void {
  useEffect(() => {
    const platformWindow = getDefaultPlatform().window;
    if (!enabled || !platformWindow) {
      return;
    }

    let cancelled = false;

    const setupListener = async () => {
      const unlisten = await platformWindow.onDragDropEvent((payload) => {
        if (cancelled) return;
        if (payload.type === "drop" && payload.paths.length > 0) {
          useLibraryStore.getState().importFiles(payload.paths);
        }
      });

      if (cancelled) {
        unlisten();
      } else {
        cleanupRef = unlisten;
      }
    };

    let cleanupRef: (() => void) | undefined;
    setupListener();

    return () => {
      cancelled = true;
      cleanupRef?.();
    };
  }, [enabled]);
}
