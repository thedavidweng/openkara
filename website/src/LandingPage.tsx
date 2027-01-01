import { Code, Download, Share } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { AppPreview } from "./AppPreview";
import { SiteFooter } from "./components/SiteFooter";
import { SiteHeader } from "./components/SiteHeader";
import { documentHref, withBase, type SiteLanguage } from "./document-route";
import {
  RELEASES_URL,
  SOURCE_URL,
  useDocumentLanguage,
  useSiteTheme,
} from "./site-locale";

// Headings are lists of phrases: lines break between them, not inside.
const COPY = {
  en: {
    title: "OpenKara | Your music, on your stage",
    hero: ["Your music, ", "on your stage."],
    intro:
      "On-device AI vocal separation, synced lyrics, and precise mixing turn the music you already own into a full karaoke experience. Free and open source.",
    download: "Download free",
    source: "View source",
    send: "Send download link to computer",
    copied: "Link copied",
    copyFailed: "Copy this download link",
    platforms: "For macOS, Windows, and Linux",
    upgrade: "Upgrade guide",
    demo: "App demo",
    sections: [
      {
        id: "features",
        heading: ["Turn every song ", "into karaoke."],
        body: "Separate vocals, drums, bass, and other instruments on your computer. Use two stems for a quick backing track or four for complete control.",
        image: "mixer",
        size: [1282, 1022],
        alt: "The OpenKara mixer: a volume slider each for vocals, accompaniment, drums, bass, and other, with key and speed below",
        details: [
          [
            "2 or 4 stems",
            "Make a quick instrumental or control each part independently.",
          ],
          [
            "Live mixing",
            "Adjust every stem during playback without processing again.",
          ],
        ],
      },
      {
        id: "workflow",
        heading: ["Import once. ", "Sing anytime."],
        body: "OpenKara keeps metadata, stems, and lyrics together in a self-contained library that can live on your computer, NAS, USB drive, or in the cloud via Dropbox and Google Drive.",
        image: "library",
        size: [1034, 1196],
        alt: "The OpenKara song list: songs separated into four stems, with cover art, artist, and length",
        details: [
          [
            "Synced lyrics",
            "Use timed lyrics, embedded lyrics, LRC files, and CD+G.",
          ],
          [
            "Portable library",
            "Back up or move one self-contained library directory.",
          ],
        ],
      },
    ],
    closing: ["Turn your music ", "into karaoke tonight."],
  },
  "zh-CN": {
    title: "OpenKara | 你的音乐，你的舞台",
    hero: ["你的音乐，", "你的舞台。"],
    intro:
      "用端侧 AI 人声分离、同步歌词和精细混音，把你已经拥有的音乐变成完整的卡拉 OK 体验。免费开源。",
    download: "免费下载",
    source: "查看源代码",
    send: "把下载链接发到电脑",
    copied: "链接已复制",
    copyFailed: "请复制这个下载链接",
    platforms: "支持 macOS、Windows 和 Linux",
    upgrade: "升级指南",
    demo: "应用演示",
    sections: [
      {
        id: "features",
        heading: ["每首歌", "都能唱。"],
        body: "在本地分离人声、鼓、贝斯和其他乐器。双轨模式快速拿到伴奏，四轨模式逐轨控制。",
        image: "mixer",
        size: [1282, 1022],
        alt: "OpenKara 混音面板：人声、伴奏、鼓、贝斯和其他乐器各有一条音量滑块，下方可调音调和速度",
        details: [
          ["2 轨或 4 轨", "想要快速伴奏，还是逐轨独立控制，都行。"],
          ["实时混音", "播放时直接调各轨音量，不用重新处理。"],
        ],
      },
      {
        id: "workflow",
        heading: ["导入一次，", "随时开唱。"],
        body: "OpenKara 把元数据、分轨和歌词集中在一个自包含曲库里，可以放在电脑、NAS、U 盘上，或通过 Dropbox、Google Drive 存到云端。",
        image: "library",
        size: [1034, 1196],
        alt: "OpenKara 曲库列表：已分离为四轨的歌曲，显示封面、歌手和时长",
        details: [
          ["同步歌词", "支持时间同步歌词、内嵌歌词、.lrc 文件和 CD+G。"],
          ["可移植曲库", "一个自包含目录就能备份或搬到别的设备。"],
        ],
      },
    ],
    closing: ["今晚就把你的音乐", "变成卡拉 OK。"],
  },
} as const;

type Copy = (typeof COPY)[SiteLanguage];

function Phrases({ of }: { of: readonly string[] }) {
  return of.map((phrase) => <span key={phrase}>{phrase}</span>);
}

/** OpenKara runs on computers, so phones hand the link over instead. */
function DownloadButton({ copy }: { copy: Copy }) {
  const [copied, setCopied] = useState(false);
  const [failed, setFailed] = useState(false);
  const [statusMessage, setStatusMessage] = useState<
    "" | "copied" | "copyFailed"
  >("");
  const buttonRef = useRef<HTMLButtonElement>(null);
  const fallbackRef = useRef<HTMLAnchorElement>(null);
  const restoreFocusRef = useRef(false);
  const statusMessageRef = useRef<"" | "copied" | "copyFailed">("");
  const announceFrameRef = useRef<number | null>(null);

  useEffect(() => {
    return () => {
      if (announceFrameRef.current !== null) {
        cancelAnimationFrame(announceFrameRef.current);
      }
    };
  }, []);

  useEffect(() => {
    if (failed && restoreFocusRef.current) {
      restoreFocusRef.current = false;
      fallbackRef.current?.focus();
    }
  }, [failed]);

  const announce = (next: "copied" | "copyFailed") => {
    const hadPendingFrame = announceFrameRef.current !== null;
    if (announceFrameRef.current !== null) {
      cancelAnimationFrame(announceFrameRef.current);
      announceFrameRef.current = null;
    }
    if (statusMessageRef.current === next || hadPendingFrame) {
      statusMessageRef.current = "";
      setStatusMessage("");
      announceFrameRef.current = requestAnimationFrame(() => {
        announceFrameRef.current = null;
        statusMessageRef.current = next;
        setStatusMessage(next);
      });
      return;
    }
    statusMessageRef.current = next;
    setStatusMessage(next);
  };

  const fail = () => {
    const button = buttonRef.current;
    restoreFocusRef.current =
      button !== null &&
      document.activeElement !== null &&
      button.contains(document.activeElement);
    setFailed(true);
    announce("copyFailed");
  };

  const send = async () => {
    setFailed(false);
    if ("share" in navigator) {
      try {
        await navigator.share({ title: "OpenKara", url: RELEASES_URL });
      } catch (error) {
        // Closing the share sheet is not a failure.
        if (!(error instanceof DOMException && error.name === "AbortError"))
          fail();
      }
    } else {
      try {
        await (navigator as Navigator).clipboard.writeText(RELEASES_URL);
        setCopied(true);
        announce("copied");
      } catch {
        fail();
      }
    }
  };
  return (
    <>
      <a className="button button-primary on-computer" href={RELEASES_URL}>
        <Download size={18} aria-hidden="true" />
        {copy.download}
      </a>
      {failed ? (
        <a
          ref={fallbackRef}
          className="button button-primary on-phone"
          href={RELEASES_URL}
        >
          <Download size={18} aria-hidden="true" />
          <span>{copy.copyFailed}</span>
        </a>
      ) : (
        <button
          ref={buttonRef}
          type="button"
          className="button button-primary on-phone"
          onClick={send}
        >
          <Share size={18} aria-hidden="true" />
          <span>{copied ? copy.copied : copy.send}</span>
        </button>
      )}
      <span
        className="sr-only"
        role="status"
        aria-live="polite"
        aria-atomic="true"
      >
        {statusMessage ? copy[statusMessage] : ""}
      </span>
    </>
  );
}

function SourceButton({
  copy,
  className = "",
}: {
  copy: Copy;
  className?: string;
}) {
  return (
    <a className={`button ${className}`} href={SOURCE_URL}>
      <Code size={18} aria-hidden="true" />
      {copy.source}
    </a>
  );
}

export function LandingPage({ language: initialLanguage }: { language?: SiteLanguage } = {}) {
  // The inline script in index.html chose it from the last visit or the browser.
  // /zh/ pins Chinese; the root page keeps the saved or browser preference.
  const language: SiteLanguage =
    initialLanguage ?? (document.documentElement.lang as SiteLanguage);
  const { theme, toggleTheme } = useSiteTheme();
  const copy = COPY[language];
  useDocumentLanguage(language, copy.title);

  return (
    <>
      <SiteHeader
        language={language}
        languageSwitch={
          initialLanguage
            ? { href: withBase("/") }
            : { href: withBase("/zh/") }
        }
        theme={theme}
        onToggleTheme={toggleTheme}
      />

      <main id="main-content" tabIndex={-1} className="landing container">
        <section className="hero">
          <h1 key={language}>
            <Phrases of={copy.hero} />
          </h1>
          <p>{copy.intro}</p>
          <div className="actions">
            <DownloadButton copy={copy} />
            <SourceButton copy={copy} className="on-computer" />
            <small>
              {copy.platforms}
              <a href={`${documentHref(language, "faq")}#upgrade`}>
                {copy.upgrade}
              </a>
            </small>
          </div>
        </section>

        <section className="demo-section" aria-label={copy.demo}>
          <AppPreview language={language} theme={theme} />
        </section>

        {copy.sections.map((section) => (
          <section className="feature" id={section.id} key={section.id}>
            <div className="feature-intro">
              <h2>
                <Phrases of={section.heading} />
              </h2>
              <p>{section.body}</p>
            </div>
            <img
              src={withBase(
                `/img/preview/${language}-${theme}-${section.image}.webp`,
              )}
              alt={section.alt}
              width={section.size[0]}
              height={section.size[1]}
              loading="lazy"
            />
            <dl>
              {section.details.map(([term, detail]) => (
                <div key={term}>
                  <dt>{term}</dt>
                  <dd>{detail}</dd>
                </div>
              ))}
            </dl>
          </section>
        ))}

        <section className="closing">
          <h2>
            <Phrases of={copy.closing} />
          </h2>
          <div className="actions">
            <DownloadButton copy={copy} />
            <SourceButton copy={copy} />
          </div>
        </section>
      </main>

      <SiteFooter language={language} />
    </>
  );
}
