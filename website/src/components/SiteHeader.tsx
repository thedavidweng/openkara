import { Moon, Sun } from "lucide-react";
import type { ReactNode } from "react";
import { withBase, type SiteLanguage } from "../document-route";
import { SITE_CHROME, type SiteTheme } from "../site-locale";

export type { SiteTheme };

interface SiteHeaderProps {
  brandHref: string;
  brandAriaLabel?: string;
  navLabel: string;
  language: SiteLanguage;
  theme: SiteTheme;
  onToggleTheme: () => void;
  center?: ReactNode;
  languageControl: ReactNode;
  action?: ReactNode;
}

export function SiteHeader({
  brandHref,
  brandAriaLabel,
  navLabel,
  language,
  theme,
  onToggleTheme,
  center,
  languageControl,
  action,
}: SiteHeaderProps) {
  const chrome = SITE_CHROME[language];
  const themeLabel = theme === "dark" ? chrome.themeLight : chrome.themeDark;

  return (
    <header className="site-header">
      <nav className="site-nav" aria-label={navLabel}>
        <a
          className="brand"
          href={brandHref}
          aria-label={brandAriaLabel ?? chrome.homeLink}
        >
          <img src={withBase("/img/openkara-app-icon.png")} alt="" />
          <span>OpenKara</span>
        </a>
        {center}
        <div className="nav-actions">
          {languageControl}
          <button
            className="icon-button theme-button"
            type="button"
            onClick={onToggleTheme}
            aria-label={themeLabel}
            title={themeLabel}
          >
            {theme === "dark" ? (
              <Moon size={17} aria-hidden="true" />
            ) : (
              <Sun size={17} aria-hidden="true" />
            )}
          </button>
          {action}
        </div>
      </nav>
    </header>
  );
}
