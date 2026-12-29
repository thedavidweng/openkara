import { documentHref, type SiteLanguage } from "../document-route";
import { RELEASES_URL, SITE_CHROME, SOURCE_URL } from "../site-locale";
import { Brand } from "./Brand";

export function SiteFooter({ language }: { language: SiteLanguage }) {
  const chrome = SITE_CHROME[language];
  return (
    <footer className="site-footer">
      <div className="container">
        <div className="footer-brand">
          <Brand language={language} />
          <small>© {new Date().getFullYear()} OpenKara</small>
        </div>
        <nav aria-label={chrome.product}>
          <h2>{chrome.product}</h2>
          <a href={RELEASES_URL}>{chrome.download}</a>
          <a href={documentHref(language, "faq")}>{chrome.faq}</a>
          <a href={documentHref(language, "support")}>{chrome.support}</a>
          <a href={SOURCE_URL}>{chrome.source}</a>
          <a href={`${SOURCE_URL}/blob/main/CHANGELOG.md`}>
            {chrome.changelog}
          </a>
        </nav>
        <nav aria-label={chrome.legal}>
          <h2>{chrome.legal}</h2>
          <a href={documentHref(language, "privacy")}>{chrome.privacy}</a>
          <a href={documentHref(language, "terms")}>{chrome.terms}</a>
          <a href={`${SOURCE_URL}/blob/main/LICENSE`}>{chrome.license}</a>
        </nav>
      </div>
    </footer>
  );
}
