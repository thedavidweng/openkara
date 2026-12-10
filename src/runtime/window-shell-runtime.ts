import { MenuItem, PredefinedMenuItem, Submenu } from "@tauri-apps/api/menu";
import type { CreateWindowMenuOptions } from "@/platform/types";

export interface DesktopMenuResources {
  edit: Submenu;
  file: Submenu;
  help: Submenu;
  window: Submenu;
}

export async function createDesktopTitlebarMenus({
  actions,
  labels,
}: CreateWindowMenuOptions): Promise<DesktopMenuResources> {
  const file = await Submenu.new({
    text: labels.file,
    items: [
      await MenuItem.new({
        accelerator: "CmdOrCtrl+O",
        action: () => {
          void actions.importFiles();
        },
        id: "window.file.import",
        text: labels.import,
      }),
      await MenuItem.new({
        accelerator: "CmdOrCtrl+,",
        action: () => {
          void actions.openSettings();
        },
        id: "window.file.settings",
        text: labels.settings,
      }),
      await PredefinedMenuItem.new({ item: "Separator" }),
      await PredefinedMenuItem.new({
        item: "CloseWindow",
        text: labels.closeWindow,
      }),
    ],
  });

  const edit = await Submenu.new({
    text: labels.edit,
    items: [
      await PredefinedMenuItem.new({
        item: "Undo",
        text: labels.undo,
      }),
      await PredefinedMenuItem.new({
        item: "Redo",
        text: labels.redo,
      }),
      await PredefinedMenuItem.new({ item: "Separator" }),
      await PredefinedMenuItem.new({
        item: "Cut",
        text: labels.cut,
      }),
      await PredefinedMenuItem.new({
        item: "Copy",
        text: labels.copy,
      }),
      await PredefinedMenuItem.new({
        item: "Paste",
        text: labels.paste,
      }),
      await PredefinedMenuItem.new({
        item: "SelectAll",
        text: labels.selectAll,
      }),
    ],
  });

  const window = await Submenu.new({
    text: labels.window,
    items: [
      await PredefinedMenuItem.new({
        item: "Minimize",
        text: labels.minimize,
      }),
      await PredefinedMenuItem.new({
        item: "Maximize",
        text: labels.maximize,
      }),
      await PredefinedMenuItem.new({ item: "Separator" }),
      await PredefinedMenuItem.new({
        item: "CloseWindow",
        text: labels.closeWindow,
      }),
    ],
  });

  const help = await Submenu.new({
    text: labels.help,
    items: [
      await PredefinedMenuItem.new({
        item: { About: null },
        text: labels.about,
      }),
    ],
  });

  return { edit, file, help, window };
}

export async function destroyDesktopTitlebarMenus(
  menus: Partial<DesktopMenuResources> | null,
): Promise<void> {
  if (!menus) {
    return;
  }

  await Promise.all(
    Object.values(menus).map((menu) => menu?.close().catch(() => undefined)),
  );
}
