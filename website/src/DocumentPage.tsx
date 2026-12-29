import { ChevronDown } from "lucide-react";
import { useEffect, useMemo, useState } from "react";
import faqEn from "../faq.md?raw";
import privacyEn from "../privacy.md?raw";
import supportEn from "../support.md?raw";
import termsEn from "../terms.md?raw";
import faqZh from "../zh/faq.md?raw";
import privacyZh from "../zh/privacy.md?raw";
import supportZh from "../zh/support.md?raw";
import termsZh from "../zh/terms.md?raw";
import { SiteFooter } from "./components/SiteFooter";
import { SiteHeader } from "./components/SiteHeader";
import {
  documentHref,
  type DocumentRoute,
  type DocumentSlug,
  type SiteLanguage,
} from "./document-route";
import { Blocks, parseMarkdown, type Block, type Section } from "./markdown";
import { useDocumentLanguage, useSiteTheme } from "./site-locale";

const CONTENT: Record<DocumentSlug, Record<SiteLanguage, string>> = {
  faq: { en: faqEn, "zh-CN": faqZh },
  privacy: { en: privacyEn, "zh-CN": privacyZh },
  support: { en: supportEn, "zh-CN": supportZh },
  terms: { en: termsEn, "zh-CN": termsZh },
};

const COPY = {
  en: { topics: "Topics", upgradeSteps: "Upgrade steps" },
  "zh-CN": { topics: "问题分类", upgradeSteps: "升级步骤" },
} as const;

/** The questions of a section: each third-level heading with what follows it. */
function questions(body: Block[]) {
  const found: { question: string; answer: Block[] }[] = [];
  for (const block of body) {
    if (block.type === "heading") {
      found.push({ question: block.value, answer: [] });
    } else found.at(-1)?.answer.push(block);
  }
  return found;
}

function FaqSection({
  section,
  language,
}: {
  section: Section;
  language: SiteLanguage;
}) {
  const id = section.nav?.id;
  const [upgradeOpen, setUpgradeOpen] = useState(
    () => id === "upgrade" && location.hash === "#upgrade",
  );
  useEffect(() => {
    if (id !== "upgrade") return;
    const open = (event: Event) => {
      if (event.type === "openkara-upgrade") setUpgradeOpen(true);
      else setUpgradeOpen(location.hash === "#upgrade");
    };
    addEventListener("hashchange", open);
    addEventListener("openkara-upgrade", open);
    return () => {
      removeEventListener("hashchange", open);
      removeEventListener("openkara-upgrade", open);
    };
  }, [id]);
  // The upgrade guide is one procedure, not a list of questions.
  const items =
    id === "upgrade"
      ? [{ question: COPY[language].upgradeSteps, answer: section.body }]
      : questions(section.body);

  return (
    <section id={id}>
      <h2>{section.heading}</h2>
      {items.length === 0 ? (
        <div className="link-rows">
          <Blocks of={section.body} />
        </div>
      ) : (
        <div className="questions">
          {items.map(({ question, answer }, index) => (
            <details
              key={question}
              open={
                id === "upgrade" ? upgradeOpen : id === "start" && index === 0
              }
              onToggle={
                id === "upgrade"
                  ? (event) => setUpgradeOpen(event.currentTarget.open)
                  : undefined
              }
            >
              <summary>
                {question}
                <ChevronDown size={20} aria-hidden="true" />
              </summary>
              <div className="prose">
                <Blocks of={answer} />
              </div>
            </details>
          ))}
        </div>
      )}
    </section>
  );
}

export function DocumentPage({ language, slug }: DocumentRoute) {
  const { theme, toggleTheme } = useSiteTheme();
  const { title, intro, sections } = useMemo(
    () => parseMarkdown(CONTENT[slug][language]),
    [language, slug],
  );
  useDocumentLanguage(language, `${title} | OpenKara`);

  // The browser looked for the anchor before the page was rendered.
  useEffect(() => {
    if (location.hash) {
      document.getElementById(location.hash.slice(1))?.scrollIntoView();
    }
  }, []);

  return (
    <>
      <SiteHeader
        language={language}
        languageSwitch={{
          href: documentHref(language === "en" ? "zh-CN" : "en", slug),
        }}
        theme={theme}
        onToggleTheme={toggleTheme}
        currentPage={slug === "faq" ? "faq" : undefined}
      />

      <main id="main-content" tabIndex={-1} className="document container">
        <div className="document-intro">
          <h1>{title}</h1>
          <Blocks of={intro} />
        </div>
        {slug === "faq" ? (
          <div className="faq">
            <nav aria-label={COPY[language].topics}>
              {sections.map(({ nav }) =>
                nav ? (
                  <a
                    href={`#${nav.id}`}
                    key={nav.id}
                    onClick={() => {
                      if (nav.id === "upgrade")
                        dispatchEvent(new Event("openkara-upgrade"));
                    }}
                  >
                    {nav.label}
                  </a>
                ) : null,
              )}
            </nav>
            <div className="faq-sections">
              {sections.map((section) => (
                <FaqSection
                  key={section.heading}
                  section={section}
                  language={language}
                />
              ))}
            </div>
          </div>
        ) : (
          <article className="prose">
            {sections.map((section) => (
              <section key={section.heading}>
                <h2>{section.heading}</h2>
                <Blocks of={section.body} />
              </section>
            ))}
          </article>
        )}
      </main>

      <SiteFooter language={language} />
    </>
  );
}
