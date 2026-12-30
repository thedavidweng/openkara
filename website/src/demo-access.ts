/** An element of the app, as MyGo's automation protocol describes it. */
interface AppNode {
  id: string;
  parent?: string;
  role: string;
  label?: string;
  value?: string;
  placeholder?: string;
  description?: string;
  bounds: { x: number; y: number; width: number; height: number };
  states?: string[];
  actions?: string[];
  min?: number;
  max?: number;
  now?: number;
  keyShortcuts?: string;
  selection?: [number, number];
  level?: number;
  posInSet?: number;
  setSize?: number;
  current?: string;
  hasPopup?: string;
  controls?: string[];
  roleDescription?: string;
}

export interface AppTree {
  focus?: string;
  nodes: AppNode[];
}

/** ARIA roles by the app's, where the names differ. "" is plain text. */
const ROLES: Record<string, string> = {
  text: "",
  // The page has its own landmarks; the app's are sections of the demo.
  main: "region",
  banner: "group",
  contentInfo: "group",
  complementary: "region",
  scroll: "group",
  popup: "group",
  checkBox: "checkbox",
  progress: "progressbar",
  textField: "textbox",
  image: "img",
  popUpButton: "button",
  menuButton: "button",
  toggleButton: "button",
  disclosure: "button",
  colorWell: "button",
  comboBox: "combobox",
  tabList: "tablist",
  tabPanel: "tabpanel",
  splitter: "separator",
  columnHeader: "columnheader",
  rowHeader: "rowheader",
  treeItem: "treeitem",
  treeGrid: "treegrid",
  listItem: "listitem",
  radioGroup: "radiogroup",
  stepper: "spinbutton",
  alertDialog: "alertdialog",
  menuBar: "menubar",
  menuItem: "menuitem",
  menuItemCheckBox: "menuitemcheckbox",
  menuItemRadio: "menuitemradio",
};

/** Roles whose arrow keys move between items, of which Tab reaches one. */
const ONE_TAB_STOP = new Set([
  "radio",
  "tab",
  "option",
  "treeitem",
  "listitem",
]);
const CHECKED = new Set([
  "checkbox",
  "radio",
  "switch",
  "menuitemcheckbox",
  "menuitemradio",
]);
const SELECTED = new Set(["tab", "option", "row", "treeitem", "gridcell"]);
const RANGED = new Set(["slider", "progressbar", "meter", "spinbutton"]);

const isOriented = (node: AppNode) =>
  node.states?.some((state) => ["vertical", "horizontal"].includes(state));

function attributes(node: AppNode, role: string, appWidth: number) {
  const states = new Set(node.states);
  const text = role === "textbox" || role === "combobox";
  const flag = (on: boolean) => (on ? "true" : undefined);
  const checked = states.has("mixed") ? "mixed" : String(states.has("checked"));
  return {
    role: role === "textbox" && states.has("search") ? "searchbox" : role,
    // A button that shows a choice reads as its name and the choice.
    "aria-label":
      role === "button" && node.value
        ? `${node.label}, ${node.value}`
        : node.label,
    "aria-description":
      node.description === node.label ? undefined : node.description,
    "aria-disabled": flag(states.has("disabled")),
    "aria-busy": flag(states.has("busy")),
    "aria-invalid": flag(states.has("invalid")),
    "aria-readonly": text ? flag(states.has("readOnly")) : undefined,
    "aria-checked": CHECKED.has(role) ? checked : undefined,
    "aria-pressed":
      node.role === "toggleButton" ||
      (role === "button" && states.has("checked"))
        ? checked
        : undefined,
    "aria-selected": SELECTED.has(role)
      ? String(states.has("selected"))
      : undefined,
    "aria-expanded": states.has("expandable")
      ? String(states.has("expanded"))
      : undefined,
    "aria-current": node.current,
    "aria-haspopup": node.hasPopup,
    "aria-keyshortcuts": node.keyShortcuts,
    "aria-roledescription": node.roleDescription,
    "aria-level": node.level?.toString(),
    "aria-posinset": node.posInSet?.toString(),
    "aria-setsize": node.posInSet && node.setSize?.toString(),
    // ARIA has no orientation for groups.
    "aria-orientation":
      role === "group"
        ? undefined
        : ["vertical", "horizontal"].find((state) => states.has(state)),
    ...(RANGED.has(role) && {
      "aria-valuemin": node.min?.toString(),
      "aria-valuemax": node.max?.toString(),
      "aria-valuenow": node.now?.toString(),
      "aria-valuetext": node.value,
    }),
    // MyGo reports no range for a splitter: it is as far across as it stands.
    ...(role === "separator" && {
      "aria-valuenow": Math.round(
        ((node.bounds.x + node.bounds.width) / appWidth) * 100,
      ).toString(),
    }),
    placeholder: text ? node.placeholder : undefined,
  };
}

/**
 * The app draws on a canvas, which says nothing to assistive technology. This
 * keeps an invisible element over each of the app's, with its name, role and
 * state, so that screen readers read the demo and Tab goes through its controls.
 * The app stays in charge: focus and presses go to it, and what they change
 * comes back with the next tree.
 */
export function mirrorApp(
  root: HTMLElement,
  act: (seq: number, id: string, action: "focus" | "press") => void,
) {
  const elements = new Map<string, HTMLElement>();
  const ids = new WeakMap<HTMLElement, string>();
  let seq = 0;
  let following = false;
  let lastFocus = "";
  let pendingFocus = false;

  const focusTarget = () => {
    const last = elements.get(lastFocus);
    return (
      (last?.hasAttribute("tabindex") ? last : null) ??
      root.querySelector<HTMLElement>('[tabindex="0"]')
    );
  };

  const idOf = (event: Event) => ids.get(event.target as HTMLElement);
  root.addEventListener("focusin", (event) => {
    const id = idOf(event);
    if (id && !following) act(++seq, id, "focus");
  });
  // Assistive technology presses elements with clicks; the pointer's own go to
  // the canvas.
  root.addEventListener("click", (event) => {
    const id = idOf(event);
    if (id) act(++seq, id, "press");
  });

  const focus = () => {
    const target = focusTarget();
    if (target) {
      pendingFocus = false;
      target.focus({ preventScroll: true });
      return;
    }
    pendingFocus = true;
    root.focus({ preventScroll: true });
  };

  const update = (tree: AppTree, treeSeq: number) => {
    const inside = root.contains(document.activeElement);
    lastFocus = tree.focus ?? "";
    const byId = new Map(tree.nodes.map((node) => [node.id, node]));
    const parents = new Set(tree.nodes.map((node) => node.parent));
    for (const [id, element] of elements) {
      if (byId.has(id)) continue;
      element.remove();
      elements.delete(id);
    }
    const next = new Map<HTMLElement, ChildNode | null>();
    const groups = new Map<string, AppNode[]>();
    for (const node of tree.nodes) {
      const role = ROLES[node.role] ?? node.role;
      const tag =
        role === "textbox" || role === "combobox"
          ? node.states?.includes("multiline")
            ? "textarea"
            : "input"
          : "div";
      let element = elements.get(node.id);
      if (element?.localName !== tag) {
        element?.remove();
        element = document.createElement(tag);
        elements.set(node.id, element);
        ids.set(element, node.id);
      }

      const parent = byId.get(node.parent ?? "");
      const container = (parent && elements.get(parent.id)) ?? root;
      const at = next.has(container)
        ? next.get(container)!
        : container.firstChild;
      if (at !== element) container.insertBefore(element, at);
      next.set(container, element.nextSibling);

      // Browsers announce the text of a live region as it changes, not its label.
      const says =
        role === "" ||
        ((role === "status" || role === "alert") && !parents.has(node.id));
      if (says) {
        if (element.textContent !== (node.label ?? ""))
          element.textContent = node.label ?? "";
      }
      for (const [name, value] of Object.entries(
        attributes(node, role, root.offsetWidth),
      )) {
        if (says && name === "aria-label") continue;
        if (!value) element.removeAttribute(name);
        else if (element.getAttribute(name) !== value)
          element.setAttribute(name, value);
      }
      if (
        element instanceof HTMLInputElement ||
        element instanceof HTMLTextAreaElement
      ) {
        if (element.value !== (node.value ?? ""))
          element.value = node.value ?? "";
        if (node.selection && element === document.activeElement)
          element.setSelectionRange(...node.selection);
      }

      if (node.states?.includes("focusable")) {
        const grouped =
          ONE_TAB_STOP.has(role) ||
          (parent?.role === "group" && isOriented(parent));
        element.tabIndex = grouped || role === "list" ? -1 : 0;
        if (grouped)
          groups.set(parent!.id, [...(groups.get(parent!.id) ?? []), node]);
      } else {
        element.removeAttribute("tabindex");
      }

      const { x, y, width, height } = node.bounds;
      const { style } = element;
      style.left = `${x - (parent?.bounds.x ?? 0)}px`;
      style.top = `${y - (parent?.bounds.y ?? 0)}px`;
      style.width = `${width}px`;
      style.height = `${height}px`;
    }

    for (const items of groups.values()) {
      const stop =
        items.find((node) => node.id === tree.focus) ??
        items.find((node) => node.current) ??
        items.find((node) =>
          node.states?.some((state) => ["checked", "selected"].includes(state)),
        ) ??
        items[0];
      elements.get(stop.id)!.tabIndex = 0;
    }

    if (pendingFocus) {
      if (document.activeElement !== root) {
        pendingFocus = false;
      } else {
        const target = focusTarget();
        if (target) {
          pendingFocus = false;
          target.focus({ preventScroll: true });
          return;
        }
      }
    }

    // The app moved the focus, as into a dialog it opened. A tree from before
    // the page's own last move knows nothing of that yet.
    const focused = elements.get(tree.focus ?? "");
    if (inside && treeSeq === seq && focused !== document.activeElement) {
      following = true;
      if (focused) focused.focus({ preventScroll: true });
      else if (!root.contains(document.activeElement))
        root.focus({ preventScroll: true });
      following = false;
    }
  };

  return { update, focus };
}
