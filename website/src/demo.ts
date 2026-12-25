import { withBase, type SiteLanguage } from "./document-route";
import type { SiteTheme } from "./site-locale";

// The app renders at the poster's size and is scaled to the stage, so its first
// frame lines up with the poster. Phones get the app at a phone-friendly window
// size instead of a shrunken desktop window. scripts/website-posters.mjs shoots
// the posters at the same sizes, song and position: One Last Kiss at 1:03.
export const DEMO_LAYOUTS = {
  desktop: { width: 1426, height: 803, query: "" },
  phone: { width: 460, height: 627, query: "&sidebar=0" },
} as const;
export type DemoLayout = keyof typeof DEMO_LAYOUTS;

const SONG = "497e71c2f63afd026ce1fb70b4d309471f06bdea1e65bc2be9a898dd0e55ff45";
const POSITION_MS = 63000;

export const demoSupported =
  "transferControlToOffscreen" in HTMLCanvasElement.prototype;

export interface Demo {
  setPlaying(playing: boolean): void;
  engage(): void;
  stop(): void;
}

const MODIFIERS = ["shiftKey", "altKey", "ctrlKey", "metaKey"] as const;
const POINTER = [
  "button",
  "buttons",
  "pointerId",
  "pointerType",
  "isPrimary",
  "pressure",
  "timeStamp",
  ...MODIFIERS,
] as const;
const WHEEL = ["deltaX", "deltaY", "deltaMode", ...MODIFIERS] as const;
const KEY = [
  "key",
  "code",
  "keyCode",
  "repeat",
  "isComposing",
  ...MODIFIERS,
] as const;

function pick<T extends object>(event: T, names: readonly (keyof T)[]) {
  return Object.fromEntries(names.map((name) => [name, event[name]]));
}

/**
 * Runs the app in a worker that draws to a canvas in the stage, and hands it
 * the visitor's input. The protocol is described in preview/worker.js.
 */
export function startDemo({
  stage,
  layout,
  language,
  theme,
  onReady,
  onFailed,
  onEngaged,
  onDisengaged,
}: {
  stage: HTMLElement;
  layout: DemoLayout;
  language: SiteLanguage;
  theme: SiteTheme;
  onReady: () => void;
  onFailed: () => void;
  onEngaged: () => void;
  onDisengaged: () => void;
}): Demo {
  const { width, height, query } = DEMO_LAYOUTS[layout];
  // One canvas for the app's window and one for Settings over it.
  const app = document.createElement("div");
  app.className = "demo-app";
  app.setAttribute("aria-hidden", "true");
  const canvases = [0, 1].map(() => document.createElement("canvas"));
  app.append(...canvases);
  // The app draws its own text fields; this takes the keyboard for them.
  const keyboard = document.createElement("textarea");
  keyboard.className = "demo-keyboard";
  keyboard.tabIndex = -1;
  keyboard.setAttribute("aria-hidden", "true");
  // Phones show their keyboard only while the app is taking text.
  keyboard.inputMode = "none";
  keyboard.autocapitalize = "off";
  keyboard.spellcheck = false;
  stage.append(app, keyboard);

  const worker = new Worker(
    withBase(
      `/preview/worker.js?lang=${language}&theme=${theme}&song=${SONG}&t=${POSITION_MS}${query}`,
    ),
  );
  const listeners = new AbortController();
  const { signal } = listeners;
  let engageDemo = () => {
    keyboard.focus({ preventScroll: true });
    onEngaged();
  };

  const stop = () => {
    listeners.abort();
    resize.disconnect();
    worker.terminate();
    app.remove();
    keyboard.remove();
  };
  const fail = () => {
    stop();
    onFailed();
  };

  const scale = () => (devicePixelRatio * stage.clientWidth) / width;
  const resize = new ResizeObserver(() =>
    worker.postMessage({ type: "scale", scale: scale() }),
  );

  worker.onerror = fail;
  worker.onmessage = ({ data }) => {
    switch (data.type) {
      case "openkara-preview-ready":
        app.dataset.ready = "";
        resize.observe(stage);
        listen();
        onReady();
        break;
      case "openkara-preview-failed":
        fail();
        break;
      case "cursor":
        app.style.cursor = data.cursor;
        break;
      case "windows":
        canvases[1].hidden = data.count < 2;
        break;
      case "inputmode":
        keyboard.inputMode = data.mode;
        break;
      case "caret":
        // Input method windows open at the textarea.
        keyboard.style.left = `${(parseFloat(data.left) / width) * 100}%`;
        keyboard.style.top = `${(parseFloat(data.top) / height) * 100}%`;
        break;
    }
  };

  const offscreen = canvases.map((canvas) =>
    canvas.transferControlToOffscreen(),
  );
  worker.postMessage(
    {
      type: "init",
      canvases: offscreen,
      width,
      height,
      scale: scale(),
      reducedMotion: matchMedia("(prefers-reduced-motion: reduce)").matches,
    },
    offscreen,
  );

  function listen() {
    const send = (
      target: "canvas" | "textarea",
      event: string,
      properties: object = {},
    ) => worker.postMessage({ type: "input", target, event, properties });
    const position = (event: MouseEvent) => {
      const box = app.getBoundingClientRect();
      return {
        clientX: ((event.clientX - box.left) * width) / box.width,
        clientY: ((event.clientY - box.top) * height) / box.height,
      };
    };

    // The page keeps the wheel until the visitor clicks into the app, and gets
    // it back when the pointer leaves, so the demo never traps scrolling.
    const wheel = (event: WheelEvent) => {
      event.preventDefault();
      send("canvas", "wheel", {
        ...pick(event, WHEEL),
        // MyGo uses wheelDeltaY to tell a mouse notch from precise scrolling.
        wheelDeltaY: (event as WheelEvent & { wheelDeltaY?: number }).wheelDeltaY,
        ...position(event),
      });
    };
    // Safari does not tell which pointer a click came from.
    let touch = false;
    const engage = () => {
      keyboard.focus({ preventScroll: true });
      onEngaged();
    };
    engageDemo = engage;

    for (const type of [
      "pointermove",
      "pointerdown",
      "pointerup",
      "pointercancel",
      "pointerleave",
    ] as const) {
      app.addEventListener(
        type,
        (event) => {
          // A finger scrolls the page; its taps arrive as clicks below.
          touch = event.pointerType === "touch";
          if (touch) return;
          if (type === "pointerdown") {
            event.preventDefault();
            app.setPointerCapture(event.pointerId);
            app.addEventListener("wheel", wheel, { passive: false, signal });
            engage();
          }
          if (type === "pointerleave") {
            app.removeEventListener("wheel", wheel);
          }
          send("canvas", type, { ...pick(event, POINTER), ...position(event) });
        },
        { signal },
      );
    }
    app.addEventListener(
      "click",
      (event) => {
        if (!touch) return;
        engage();
        const tap = {
          ...position(event),
          ...pick(event, MODIFIERS),
          button: 0,
          pointerId: 1,
          pointerType: "mouse",
          isPrimary: true,
          timeStamp: event.timeStamp,
        };
        send("canvas", "pointermove", { ...tap, button: -1, buttons: 0 });
        send("canvas", "pointerdown", { ...tap, buttons: 1 });
        send("canvas", "pointerup", { ...tap, buttons: 0 });
        send("canvas", "pointerleave", { ...tap, buttons: 0 });
      },
      { signal },
    );
    app.addEventListener("contextmenu", (event) => event.preventDefault(), {
      signal,
    });

    for (const type of ["focus", "blur"] as const) {
      keyboard.addEventListener(
        type,
        () => {
          send("textarea", type);
          if (type === "blur") onDisengaged();
        },
        { signal },
      );
    }
    for (const type of ["keydown", "keyup"] as const) {
      keyboard.addEventListener(
        type,
        (event) => {
          // Tab and the browser's own shortcuts stay with the page.
          if (event.key === "Tab" || event.ctrlKey || event.metaKey) return;
          if (/^F\d+$/.test(event.key)) return;
          // Text goes on to beforeinput; the other keys would edit the
          // textarea or scroll the page.
          if (event.key.length > 1 && !event.isComposing)
            event.preventDefault();
          send("textarea", type, pick(event, KEY));
        },
        { signal },
      );
    }
    keyboard.addEventListener(
      "beforeinput",
      (event) => {
        if (event.isComposing) return;
        event.preventDefault();
        const text =
          event.data ?? event.dataTransfer?.getData("text/plain") ?? "";
        if (text) {
          send("textarea", "beforeinput", {
            inputType: "insertText",
            isComposing: false,
            data: text,
          });
        }
      },
      { signal },
    );
    for (const type of [
      "compositionstart",
      "compositionupdate",
      "compositionend",
    ] as const) {
      keyboard.addEventListener(
        type,
        (event) => {
          send("textarea", type, { data: event.data });
          if (type === "compositionend") keyboard.value = "";
        },
        { signal },
      );
    }

    document.addEventListener(
      "visibilitychange",
      () => worker.postMessage({ type: "visibility", hidden: document.hidden }),
      { signal },
    );
  }

  return {
    setPlaying: (playing) =>
      worker.postMessage({ type: playing ? "play" : "pause" }),
    engage: () => engageDemo(),
    stop,
  };
}
