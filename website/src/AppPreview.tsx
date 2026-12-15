import { useEffect, useRef, useState } from "react";
import { withBase, type SiteLanguage } from "./document-route";

type Theme = "light" | "dark";

// The preview renders the app at the poster's pixel size and scales it to the
// stage, so the live first frame lines up with the poster image.
const DESIGN_WIDTH = 1426;
const DESIGN_HEIGHT = 803;
// One Last Kiss, paused where the poster shows it (1:03).
const DEMO_SONG =
  "497e71c2f63afd026ce1fb70b4d309471f06bdea1e65bc2be9a898dd0e55ff45";
const DEMO_POSITION_MS = 63000;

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
 * stays paused for visitors who prefer reduced motion.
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
  const visibleRef = useRef(false);
  const key = `${language}-${theme}`;
  const ready = readyKey === key;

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

  // Start playback while the stage is in view; pause when it leaves.
  useEffect(() => {
    const stage = stageRef.current;
    if (!stage) return;
    const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");
    const sync = () => {
      const handle = previewHandle(frameRef.current);
      if (!handle) return;
      if (visibleRef.current && ready && !reducedMotion.matches) handle.play();
      else handle.pause();
    };
    const observer = new IntersectionObserver(
      ([entry]) => {
        visibleRef.current =
          entry.isIntersecting && entry.intersectionRatio >= 0.35;
        sync();
      },
      { threshold: [0, 0.35, 0.6] },
    );
    observer.observe(stage);
    reducedMotion.addEventListener("change", sync);
    sync();
    return () => {
      observer.disconnect();
      reducedMotion.removeEventListener("change", sync);
    };
  }, [ready]);

  const src = withBase(
    `/preview/?lang=${language}&theme=${theme}&song=${DEMO_SONG}&t=${DEMO_POSITION_MS}`,
  );

  return (
    <div
      className="preview-window"
      id="preview"
      ref={stageRef}
      data-preview-ready={ready ? "true" : "false"}
    >
      {mounted && !failed ? (
        <iframe
          key={key}
          ref={frameRef}
          className="preview-frame"
          src={src}
          title={
            language === "zh-CN" ? "OpenKara 应用演示" : "OpenKara app demo"
          }
          width={DESIGN_WIDTH}
          height={DESIGN_HEIGHT}
          tabIndex={-1}
          loading="eager"
        />
      ) : null}
      <img
        className="preview-poster"
        src={withBase(`/img/preview/${language}-${theme}.webp`)}
        alt=""
        width={DESIGN_WIDTH}
        height={DESIGN_HEIGHT}
      />
    </div>
  );
}
