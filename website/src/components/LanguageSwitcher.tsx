import { Languages } from "lucide-react";
import type { SiteLanguage } from "../document-route";

export type LanguageSwitch = { onToggle: () => void } | { href: string };

const COPY = {
  en: { lang: "zh-CN", label: "中文，切换语言" },
  "zh-CN": { lang: "en", label: "English, switch language" },
} as const;

export function LanguageSwitcher({
  language,
  to,
}: {
  language: SiteLanguage;
  to: LanguageSwitch;
}) {
  const { lang, label } = COPY[language];
  const shared = {
    className: "icon-button",
    lang,
    "aria-label": label,
    title: label,
  };
  const icon = <Languages size={20} aria-hidden="true" />;
  return "href" in to ? (
    <a {...shared} href={to.href}>
      {icon}
    </a>
  ) : (
    <button {...shared} type="button" onClick={to.onToggle}>
      {icon}
    </button>
  );
}
