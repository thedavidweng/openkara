import { Moon, Sun } from "lucide-react";
import { documentHref, withBase, type SiteLanguage } from "../document-route";
import { RELEASES_URL, SITE_CHROME, type SiteTheme } from "../site-locale";
import { Brand } from "./Brand";
import { LanguageSwitcher, type LanguageSwitch } from "./LanguageSwitcher";

export function SiteHeader({
  language,
  languageSwitch,
  theme,
  onToggleTheme,
  currentPage,
}: {
  language: SiteLanguage;
  languageSwitch: LanguageSwitch;
  theme: SiteTheme;
  onToggleTheme: () => void;
  currentPage?: "faq";
}) {
  const chrome = SITE_CHROME[language];
  const themeLabel = theme === "dark" ? chrome.themeLight : chrome.themeDark;

  return (
    <header className="site-header">
      <a className="skip-link button button-primary" href="#main-content">
        {chrome.skipToMain}
      </a>
      <nav className="site-nav container" aria-label={chrome.navigation}>
        <Brand language={language} />
        <div className="nav-links">
          <a href={withBase("/#features")}>{chrome.features}</a>
          <a href={withBase("/#workflow")}>{chrome.workflow}</a>
          <a
            href={documentHref(language, "faq")}
            aria-current={currentPage === "faq" ? "page" : undefined}
          >
            {chrome.faq}
          </a>
        </div>
        <div className="nav-actions">
          <LanguageSwitcher language={language} to={languageSwitch} />
          <button
            className="icon-button"
            type="button"
            onClick={onToggleTheme}
            aria-label={themeLabel}
            title={themeLabel}
          >
            {theme === "dark" ? (
              <Moon size={20} aria-hidden="true" />
            ) : (
              <Sun size={20} aria-hidden="true" />
            )}
          </button>
          <a className="button button-primary button-small" href={RELEASES_URL}>
            {chrome.download}
          </a>
        </div>
      </nav>
    </header>
  );
}
