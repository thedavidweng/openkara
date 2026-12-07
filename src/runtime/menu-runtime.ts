import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { getDefaultPlatform, type PlatformDialogs } from "@/platform";
import i18next from "@/lib/i18n";
import { copyDebugInfo } from "@/lib/debug-info";
import { notifyError } from "@/lib/errors";
import { defaultBackend, useBackend } from "@/lib/backend";
import { getShortcutPlatform } from "@/lib/app-shortcuts";
import { useLibraryStore } from "@/stores/library-store";
import { useLayoutStore } from "@/stores/layout-store";
import { useSettingsStore } from "@/stores/settings-store";

const APP_MENU_ACTION_EVENT = "openkara://menu-action";

export type AppMenuAction =
  | "import-files"
  | "open-settings"
  | "switch-library"
  | "toggle-sidebar"
  | "copy-debug-info";

export interface ExpandedImportPaths {
  paths: string[];
  song_count: number;
}

interface PromptImportFilesDependencies {
  importFiles: (paths: string[]) => Promise<void>;
  openDialog?: PlatformDialogs["open"];
  getDefaultAudioDir?: PlatformDialogs["getAudioDir"];
  confirmImport?: PlatformDialogs["confirm"];
  expandImportPaths?: (paths: string[]) => Promise<ExpandedImportPaths>;
  pickImportPaths?: (defaultPath?: string) => Promise<string[]>;
}

interface MenuActionDependencies {
  toggleSettings: () => void;
  importFromDialog: () => Promise<void>;
  toggleSidebar: () => void;
}

const IMPORT_FILE_EXTENSIONS = [
  "mp3",
  "flac",
  "wav",
  "ogg",
  "m4a",
  "aac",
  "wma",
  "opus",
  "aiff",
  "aif",
  "cdg",
  "zip",
  "lrc",
];

function formatImportConfirmMessage(songCount: number): string {
  return i18next
    .t("library.importPrompt.confirmMessage")
    .replace("{{songCount}}", String(songCount));
}

function countImportableSongs(paths: string[]): number {
  let songCount = 0;

  for (const path of paths) {
    const normalized = path.replace(/\\/g, "/");
    const extension = normalized
      .split("/")
      .pop()
      ?.split(".")
      .pop()
      ?.toLowerCase();
    if (extension && extension !== "cdg" && extension !== "lrc") {
      songCount += 1;
    }
  }

  return songCount;
}

export async function promptImportFiles({
  importFiles,
  openDialog,
  getDefaultAudioDir,
  confirmImport,
  expandImportPaths = defaultBackend.library.expandImportPaths,
  pickImportPaths = defaultBackend.library.pickImportPaths,
}: PromptImportFilesDependencies): Promise<void> {
  try {
    const platformDialogs = getDefaultPlatform().dialogs;
    const openPicker = openDialog ?? platformDialogs?.open;
    const getAudioDir = getDefaultAudioDir ?? platformDialogs?.getAudioDir;
    const confirmImportFn = confirmImport ?? platformDialogs?.confirm;
    if (!openPicker || !getAudioDir || !confirmImportFn) {
      throw new Error("native file dialogs are unavailable");
    }

    let defaultPath: string | undefined;

    try {
      defaultPath = (await getAudioDir()) ?? undefined;
    } catch {}
    const selectedPaths =
      getShortcutPlatform() === "mac"
        ? await pickImportPaths(defaultPath)
        : await (async () => {
            const selected = await openPicker({
              multiple: true,
              defaultPath,
              filters: [
                {
                  name: i18next.t("library.importPrompt.audioLyricsFilter"),
                  extensions: IMPORT_FILE_EXTENSIONS,
                },
              ],
            });

            return Array.isArray(selected)
              ? selected
              : selected
                ? [selected]
                : [];
          })();

    if (selectedPaths.length === 0) {
      return;
    }

    const expandedSelection = await expandImportPaths(selectedPaths);
    const songCount = countImportableSongs(expandedSelection.paths);
    if (songCount <= 0) {
      return;
    }

    const confirmed = await confirmImportFn(
      formatImportConfirmMessage(songCount),
      {
        title: i18next.t("library.importPrompt.confirmTitle"),
        kind: "warning",
        okLabel: i18next.t("library.importPrompt.confirmOk"),
        cancelLabel: i18next.t("common.cancel"),
      },
    );

    if (confirmed) {
      await importFiles(expandedSelection.paths);
    }
  } catch (error) {
    notifyError(error);
  }
}

export async function handleAppMenuAction(
  action: AppMenuAction,
  { toggleSettings, importFromDialog, toggleSidebar }: MenuActionDependencies,
): Promise<void> {
  switch (action) {
    case "open-settings":
      toggleSettings();
      return;
    case "switch-library":
      toggleSettings();
      return;
    case "toggle-sidebar":
      toggleSidebar();
      return;
    case "import-files":
      await importFromDialog();
      return;
    case "copy-debug-info": {
      try {
        await copyDebugInfo();
      } catch (error) {
        notifyError(error);
      }
      return;
    }
    default:
      return;
  }
}

export function useAppMenuRuntime(enabled: boolean): void {
  const backend = useBackend();
  const { t } = useTranslation();
  const importFiles = useLibraryStore((s) => s.importFiles);
  const toggleSidebar = useLayoutStore((s) => s.toggleSidebar);
  const toggleSettings = useSettingsStore((s) => s.toggle);

  useEffect(() => {
    void backend.settings
      .setNativeAppMenuLabels({
        file: t("windowChrome.file"),
        edit: t("windowChrome.edit"),
        view: t("windowChrome.view"),
        window: t("windowChrome.window"),
        help: t("windowChrome.help"),
        import: t("windowChrome.import"),
        settings: t("windowChrome.settings"),
        switchLibrary: t("windowChrome.switchLibrary"),
        toggleSidebar: t("toolbar.toggleSidebar"),
        copyDebugInfo: t("windowChrome.copyDebugInfo"),
      })
      .catch(() => {});
  }, [backend, t]);

  useEffect(() => {
    if (!enabled) {
      return;
    }

    let unlisten: (() => void) | undefined;
    let cancelled = false;

    getDefaultPlatform()
      .windowEvents.listen<AppMenuAction>(APP_MENU_ACTION_EVENT, (action) => {
        void handleAppMenuAction(action, {
          toggleSettings,
          importFromDialog: () =>
            promptImportFiles({
              importFiles,
              expandImportPaths: backend.library.expandImportPaths,
              pickImportPaths: backend.library.pickImportPaths,
            }),
          toggleSidebar,
        });
      })
      .then((dispose) => {
        if (cancelled) {
          dispose();
        } else {
          unlisten = dispose;
        }
      });

    return () => {
      cancelled = true;
      unlisten?.();
    };
  }, [backend, enabled, importFiles, toggleSettings, toggleSidebar]);
}
