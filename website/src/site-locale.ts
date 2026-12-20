import type { SiteLanguage } from "./document-route";

export type SiteTheme = "dark" | "light";

export const SITE_CHROME = {
  en: {
    landingTitle: "OpenKara | Your music, on your stage",
    skipToMain: "Skip to main content",
    primaryNavigation: "Primary navigation",
    documentNavigation: "Document navigation",
    homeLink: "OpenKara home",
    previewSection: "OpenKara preview",
    breadcrumb: "Breadcrumb",
    themeDark: "Switch to dark theme",
    themeLight: "Switch to light theme",
  },
  "zh-CN": {
    landingTitle: "OpenKara | 你的音乐，你的舞台",
    skipToMain: "跳至主要内容",
    primaryNavigation: "主导航",
    documentNavigation: "文档导航",
    homeLink: "OpenKara 首页",
    previewSection: "OpenKara 预览",
    breadcrumb: "面包屑导航",
    themeDark: "切换到深色主题",
    themeLight: "切换到浅色主题",
  },
} as const satisfies Record<
  SiteLanguage,
  {
    landingTitle: string;
    skipToMain: string;
    primaryNavigation: string;
    documentNavigation: string;
    homeLink: string;
    previewSection: string;
    breadcrumb: string;
    themeDark: string;
    themeLight: string;
  }
>;

export function syncDocumentMeta({
  language,
  theme,
  title,
}: {
  language: SiteLanguage;
  theme: SiteTheme;
  title: string;
}) {
  document.documentElement.dataset.theme = theme;
  document.documentElement.lang = language;
  document.title = title;
  localStorage.setItem("openkara-site-theme", theme);
  localStorage.setItem("openkara-site-language", language);
  document
    .querySelector('meta[name="theme-color"]')
    ?.setAttribute("content", theme === "dark" ? "#08090a" : "#f7f7f5");
}
