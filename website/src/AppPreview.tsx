import { Pause, Play } from "lucide-react";
import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import {
  DEMO_LAYOUTS,
  demoSupported,
  startDemo,
  type Demo,
  type DemoLayout,
} from "./demo";
import { withBase, type SiteLanguage } from "./document-route";
import type { SiteTheme } from "./site-locale";

const COPY = {
  en: {
    posterAlt:
      "OpenKara showing the synced lyrics of One Last Kiss with romanization, above the playback controls",
    pause: "Pause demo",
    play: "Play demo",
    enter: "Use the demo",
  },
  "zh-CN": {
    posterAlt:
      "OpenKara 正在显示《One Last Kiss》的同步歌词和罗马音，下方是播放控制",
    pause: "暂停演示",
    play: "播放演示",
    enter: "使用演示",
  },
} as const;

function useMedia(query: string) {
  return useSyncExternalStore(
    (changed) => {
      const media = matchMedia(query);
      media.addEventListener("change", changed);
      return () => media.removeEventListener("change", changed);
    },
    () => matchMedia(query).matches,
  );
}

/**
 * Calls start when the page has nothing better to do with the network: after it
 * loaded, or on touch devices with the visitor's first touch, which spares
 * mobile data for visits that end there. Data Saver leaves it to the Play button.
 */
function whenIdle(start: () => void) {
  const { connection } = navigator as Navigator & {
    connection?: { saveData?: boolean };
  };
  if (connection?.saveData) return () => {};
  const cancel = new AbortController();
  const options = { once: true, signal: cancel.signal };
  if (!matchMedia("(hover: hover)").matches) {
    addEventListener("touchstart", start, { ...options, passive: true });
  } else if (document.readyState === "complete") {
    start();
  } else {
    addEventListener("load", start, options);
  }
  return () => cancel.abort();
}

/**
 * The real OpenKara app, running over its poster (see demo.ts). It plays while
 * in view and is ready to use; reduced motion leaves it paused.
 */
export function AppPreview({
  language,
  theme,
}: {
  language: SiteLanguage;
  theme: SiteTheme;
}) {
  const layout: DemoLayout = useMedia("(max-width: 640px)")
    ? "phone"
    : "desktop";
  const reducedMotion = useMedia("(prefers-reduced-motion: reduce)");
  const stageRef = useRef<HTMLDivElement>(null);
  const [wanted, setWanted] = useState(false);
  const [demo, setDemo] = useState<Demo | null>(null);
  const [failed, setFailed] = useState(!demoSupported);
  const [engaged, setEngaged] = useState(false);
  const [visible, setVisible] = useState(false);
  const [choice, setChoice] = useState<"play" | "pause" | null>(null);
  const copy = COPY[language];
  const playing =
    visible && (choice === "play" || (choice === null && !reducedMotion));

  useEffect(() => whenIdle(() => setWanted(true)), []);

  useEffect(() => {
    if (!wanted || !demoSupported) return;
    const running = startDemo({
      stage: stageRef.current!,
      layout,
      language,
      theme,
      onReady: () => setDemo(running),
      onFailed: () => setFailed(true),
      onEngaged: () => setEngaged(true),
      onDisengaged: () => setEngaged(false),
    });
    return () => {
      running.stop();
      setDemo(null);
      setEngaged(false);
    };
  }, [wanted, layout, language, theme]);

  useEffect(() => {
    const observer = new IntersectionObserver(
      ([entry]) => setVisible(entry.isIntersecting),
      { threshold: 0.35 },
    );
    observer.observe(stageRef.current!);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!demo) return;
    // Leaving view pauses even when the page already considers the demo paused,
    // because the visitor may have started playback inside the app.
    if (!visible) demo.setPlaying(false);
    else demo.setPlaying(playing);
  }, [demo, playing, visible]);

  const showsPause = demo ? playing : wanted && choice === "play";
  const { width, height } = DEMO_LAYOUTS[layout];
  const poster = `/img/preview/${language}-${theme}`;

  return (
    <div className="demo" id="preview" ref={stageRef}>
      <img
        src={withBase(`${poster}${layout === "phone" ? "-phone" : ""}.webp`)}
        alt={copy.posterAlt}
        width={width}
        height={height}
        fetchPriority="high"
      />
      {demo && !failed && !engaged ? (
        <button
          type="button"
          className="demo-enter"
          onClick={() => demo.engage()}
        >
          {copy.enter}
        </button>
      ) : null}
      {/* The app has its own controls once the visitor uses it. */}
      {failed || engaged ? null : (
        <button
          type="button"
          className="demo-toggle"
          onClick={() => {
            setWanted(true);
            setChoice(showsPause ? "pause" : "play");
          }}
          aria-label={showsPause ? copy.pause : copy.play}
          title={showsPause ? copy.pause : copy.play}
        >
          {showsPause ? (
            <Pause size={18} aria-hidden="true" />
          ) : (
            <Play size={18} fill="currentColor" aria-hidden="true" />
          )}
        </button>
      )}
    </div>
  );
}
