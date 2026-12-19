import type { SiteLanguage } from "../document-route";

const SKIP_LINK_LABELS: Record<SiteLanguage, string> = {
  en: "Skip to main content",
  "zh-CN": "跳至主要内容",
};

interface SkipLinkProps {
  language: SiteLanguage;
  targetId?: string;
}

export function SkipLink({
  language,
  targetId = "main-content",
}: SkipLinkProps) {
  return (
    <a className="skip-link" href={`#${targetId}`}>
      {SKIP_LINK_LABELS[language]}
    </a>
  );
}
