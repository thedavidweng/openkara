import { useEffect, useRef, useState } from "react";
import { Pause, Play } from "lucide-react";
import { withBase, type SiteLanguage } from "./document-route";

type Theme = "light" | "dark";
type PlaybackOverride = "play" | "pause" | null;

// The preview renders the app at the poster's pixel size and scales it to the
// stage, so the live first frame lines up with the poster image.
const DESIGN_WIDTH = 1426;
const DESIGN_HEIGHT = 803;
// One Last Kiss, paused where the poster shows it (1:03).
const DEMO_SONG =
  "497e71c2f63afd026ce1fb70b4d309471f06bdea1e65bc2be9a898dd0e55ff45";
const DEMO_POSITION_MS = 63000;

const PREVIEW_COPY = {
  en: {
    frameTitle: "OpenKara app demo",
    posterAlt:
      "OpenKara desktop app showing synced lyrics, stem mixer sliders, and playback controls",
    pause: "Pause preview",
    play: "Play preview",
    loading: "Loading preview",
  },
  "zh-CN": {
    frameTitle: "OpenKara 应用演示",
    posterAlt:
      "OpenKara 桌面应用界面，展示同步歌词、分轨混音滑块和播放控制",
    pause: "暂停演示",
    play: "播放演示",
    loading: "正在加载演示",
  },
} as const;

type PreviewHandle = {
  play: () => void;
  pause: () => void;
};

function previewHandle(frame: HTMLIFrameElement | null) {
  const win = frame?.contentWindow as
    | (Window & { openkaraPreview?: PreviewHandle })
    | null
    | undefined;
  return win?.openkaraPreview;
}

/**
 * Scroll-driven demo of the real OpenKara app.
 *
 * The preview iframe starts loading as soon as the landing page mounts, long
 * before the visitor scrolls to it, so it never pops in mid-scroll. The poster
 * stays on top until the app reports its first frame, then cross-fades away.
 * Playback starts when the stage is in view, pauses when it scrolls away, and
 * stays paused for visitors who prefer reduced motion unless manually played.
 * The embedded canvas is non-interactive; playback is controlled via scroll
 * visibility and the accessible play/pause button.
 */
export function AppPreview({
  language,
  theme,
}: {
  language: SiteLanguage;
  theme: Theme;
}) {
  const stageRef = useRef<HTMLDivElement>(null);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const [mounted, setMounted] = useState(false);
  const [readyKey, setReadyKey] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const [intersecting, setIntersecting] = useState(false);
  const [visible, setVisible] = useState(false);
  const [userOverride, setUserOverride] = useState<PlaybackOverride>(null);
  const [reducedMotion, setReducedMotion] = useState(
    () =>
      typeof window !== "undefined" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches,
  );
  const key = `${language}-${theme}`;
  const ready = readyKey === key;
  const copy = PREVIEW_COPY[language];
  // The 35% threshold gates autoplay only; an explicit Play is honored
  // whenever any part of the preview intersects the viewport, and scrolling
  // completely away still pauses playback.
  const shouldPlay =
    intersecting &&
    ready &&
    !failed &&
    (userOverride === "play" ||
      (userOverride === null && visible && !reducedMotion));

  // Mount the iframe right after the landing page's first paint.
  useEffect(() => {
    let timer = 0;
    const raf = requestAnimationFrame(() => {
      timer = window.setTimeout(() => setMounted(true), 0);
    });
    return () => {
      cancelAnimationFrame(raf);
      window.clearTimeout(timer);
    };
  }, []);

  // Scale the fixed-size app to the stage width.
  useEffect(() => {
    const stage = stageRef.current;
    if (!stage) return;
    const update = () => {
      stage.style.setProperty(
        "--preview-scale",
        String(stage.clientWidth / DESIGN_WIDTH),
      );
      // The app re-reads its pixel density on resize (see preview/boot.js).
      frameRef.current?.contentWindow?.dispatchEvent(new Event("resize"));
    };
    update();
    const observer = new ResizeObserver(update);
    observer.observe(stage);
    return () => observer.disconnect();
  }, []);

  // The preview page announces its first frame.
  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (event.origin !== window.location.origin) return;
      if (event.source !== frameRef.current?.contentWindow) return;
      const type = (event.data as { type?: string } | null)?.type;
      if (type === "openkara-preview-ready") setReadyKey(key);
      if (type === "openkara-preview-failed") setFailed(true);
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [key]);

  // Track stage visibility and the visitor's reduced-motion preference.
  useEffect(() => {
    const stage = stageRef.current;
    if (!stage) return;
    const mediaQuery = window.matchMedia("(prefers-reduced-motion: reduce)");
    const onMotionChange = () => setReducedMotion(mediaQuery.matches);
    const observer = new IntersectionObserver(
      ([entry]) => {
        setIntersecting(entry.isIntersecting);
        setVisible(entry.isIntersecting && entry.intersectionRatio >= 0.35);
      },
      { threshold: [0, 0.35, 0.6] },
    );
    observer.observe(stage);
    mediaQuery.addEventListener("change", onMotionChange);
    onMotionChange();
    return () => {
      observer.disconnect();
      mediaQuery.removeEventListener("change", onMotionChange);
    };
  }, []);

  // Sync iframe playback with visibility, reduced motion, and user override.
  useEffect(() => {
    const handle = previewHandle(frameRef.current);
    if (!handle) return;
    if (shouldPlay) handle.play();
    else handle.pause();
  }, [ready, shouldPlay]);

  const src = withBase(
    `/preview/?lang=${language}&theme=${theme}&song=${DEMO_SONG}&t=${DEMO_POSITION_MS}`,
  );
  const toggleLabel = shouldPlay ? copy.pause : copy.play;

  // Keep one focusable control in the tab order while the demo loads: it is
  // the same DOM node before and after readiness, so keyboard focus never
  // skips past the demo.
  const playbackLabel = !ready ? copy.loading : toggleLabel;

  return (
    <div
      className="preview-window"
      id="preview"
      ref={stageRef}
      tabIndex={-1}
      data-preview-ready={ready ? "true" : "false"}
    >
      {mounted && !failed ? (
        <iframe
          key={key}
          ref={frameRef}
          className="preview-frame"
          src={src}
          title={copy.frameTitle}
          width={DESIGN_WIDTH}
          height={DESIGN_HEIGHT}
          tabIndex={-1}
          aria-hidden="true"
          inert
          loading="eager"
        />
      ) : null}
      <img
        className="preview-poster"
        src={withBase(`/img/preview/${language}-${theme}.webp`)}
        alt={copy.posterAlt}
        width={DESIGN_WIDTH}
        height={DESIGN_HEIGHT}
      />
      {!failed ? (
        <button
          type="button"
          className="icon-button preview-playback-button"
          onClick={() => {
            if (!ready) return;
            setUserOverride(shouldPlay ? "pause" : "play");
          }}
          aria-label={playbackLabel}
          aria-disabled={!ready}
          title={playbackLabel}
        >
          {ready && shouldPlay ? (
            <Pause size={15} aria-hidden="true" />
          ) : (
            <Play size={15} fill="currentColor" aria-hidden="true" />
          )}
        </button>
      ) : null}
    </div>
  );
}
