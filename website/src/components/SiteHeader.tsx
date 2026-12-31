import { useEffect, useRef, useState } from "react";
import { Menu, Moon, Sun, X } from "lucide-react";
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
  const [menuOpen, setMenuOpen] = useState(false);
  const menuToggleRef = useRef<HTMLButtonElement>(null);
  const menuLabel = menuOpen ? chrome.menuClose : chrome.menuOpen;
  const closeMenu = () => setMenuOpen(false);

  useEffect(() => {
    const media = window.matchMedia("(min-width: 641px)");
    const onChange = (event: MediaQueryListEvent) => {
      if (event.matches) setMenuOpen(false);
    };
    if (media.matches) setMenuOpen(false);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);

  useEffect(() => {
    if (!menuOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      setMenuOpen(false);
      menuToggleRef.current?.focus();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [menuOpen]);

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
          <button
            ref={menuToggleRef}
            className="icon-button nav-menu-toggle"
            type="button"
            aria-expanded={menuOpen}
            aria-controls="site-nav-menu"
            aria-label={menuLabel}
            title={menuLabel}
            onClick={() => setMenuOpen((open) => !open)}
          >
            {menuOpen ? (
              <X size={20} aria-hidden="true" />
            ) : (
              <Menu size={20} aria-hidden="true" />
            )}
          </button>
        </div>
        <div id="site-nav-menu" className="nav-menu" hidden={!menuOpen}>
          <a href={withBase("/#features")} onClick={closeMenu}>
            {chrome.features}
          </a>
          <a href={withBase("/#workflow")} onClick={closeMenu}>
            {chrome.workflow}
          </a>
          <a
            href={documentHref(language, "faq")}
            aria-current={currentPage === "faq" ? "page" : undefined}
            onClick={closeMenu}
          >
            {chrome.faq}
          </a>
          <a
            className="button button-primary nav-menu-download"
            href={RELEASES_URL}
            onClick={closeMenu}
          >
            {chrome.download}
          </a>
        </div>
      </nav>
    </header>
  );
}
