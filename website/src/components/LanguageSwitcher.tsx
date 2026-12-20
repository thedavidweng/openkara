import { Languages } from "lucide-react";
import type { SiteLanguage } from "../document-route";

type LanguageSwitcherProps =
  | {
      language: SiteLanguage;
      onToggle: () => void;
      href?: never;
    }
  | {
      language: SiteLanguage;
      href: string;
      onToggle?: never;
    };

const SWITCHER_COPY: Record<
  SiteLanguage,
  { label: string; ariaLabel: string }
> = {
  en: {
    label: "English",
    ariaLabel: "English, switch language",
  },
  "zh-CN": {
    label: "中文",
    ariaLabel: "中文，切换语言",
  },
};

export function LanguageSwitcher({
  language,
  href,
  onToggle,
}: LanguageSwitcherProps) {
  const targetLanguage: SiteLanguage = language === "en" ? "zh-CN" : "en";
  const { label, ariaLabel } = SWITCHER_COPY[targetLanguage];

  if (href !== undefined) {
    return (
      <a
        className="icon-button language-button"
        href={href}
        lang={targetLanguage}
        aria-label={ariaLabel}
      >
        <Languages size={16} aria-hidden="true" />
        <span>{label}</span>
      </a>
    );
  }

  return (
    <button
      className="icon-button language-button"
      type="button"
      onClick={onToggle}
      lang={targetLanguage}
      aria-label={ariaLabel}
    >
      <Languages size={16} aria-hidden="true" />
      <span>{label}</span>
    </button>
  );
}
