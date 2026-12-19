import { Moon, Sun } from "lucide-react";
import type { ReactNode } from "react";
import { withBase, type SiteLanguage } from "../document-route";

export type SiteTheme = "dark" | "light";

const THEME_LABELS: Record<SiteLanguage, Record<SiteTheme, string>> = {
  en: {
    dark: "Switch to light theme",
    light: "Switch to dark theme",
  },
  "zh-CN": {
    dark: "切换到浅色主题",
    light: "切换到深色主题",
  },
};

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
  brandAriaLabel = "OpenKara home",
  navLabel,
  language,
  theme,
  onToggleTheme,
  center,
  languageControl,
  action,
}: SiteHeaderProps) {
  const themeLabel = THEME_LABELS[language][theme];

  return (
    <header className="site-header">
      <nav className="site-nav" aria-label={navLabel}>
        <a className="brand" href={brandHref} aria-label={brandAriaLabel}>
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
