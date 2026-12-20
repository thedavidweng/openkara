import type { SiteLanguage } from "../document-route";
import { SITE_CHROME } from "../site-locale";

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
      {SITE_CHROME[language].skipToMain}
    </a>
  );
}
