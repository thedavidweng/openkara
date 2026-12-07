import { useEffect, useMemo, useRef, type ReactNode } from "react";
import { useBackend } from "@/lib/backend";
import { usePlatform } from "@/platform";
import { createLibrarySession } from "@/lib/library-session";
import {
  createSettingsController,
  type SettingsController,
} from "@/lib/settings-controller";
import { SettingsControllerContext } from "./SettingsController.context";

export function SettingsControllerProvider({
  children,
}: {
  children: ReactNode;
}) {
  const backend = useBackend();
  const { dialogs } = usePlatform();
  const controller = useMemo(
    () =>
      createSettingsController({
        backend,
        createLibrarySession: (views) =>
          createLibrarySession({ backend, views }),
        selectDirectory: async (dialogTitle) => {
          const selected = await dialogs?.open({
            directory: true,
            title: dialogTitle,
          });
          if (!selected) return null;
          return typeof selected === "string"
            ? selected
            : (selected[0] ?? null);
        },
      }),
    [backend, dialogs],
  );
  const initializedRef = useRef<SettingsController | null>(null);

  useEffect(() => {
    if (initializedRef.current === controller) {
      return;
    }

    initializedRef.current = controller;
    void controller.initialize();
  }, [controller]);

  return (
    <SettingsControllerContext value={controller}>
      {children}
    </SettingsControllerContext>
  );
}
