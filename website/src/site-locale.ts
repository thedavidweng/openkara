import { useLayoutEffect, useState } from "react";
import type { SiteLanguage } from "./document-route";

export type SiteTheme = "dark" | "light";

export const RELEASES_URL =
  "https://github.com/thedavidweng/OpenKara/releases/latest";
export const SOURCE_URL = "https://github.com/thedavidweng/OpenKara";

export const SITE_CHROME = {
  en: {
    skipToMain: "Skip to main content",
    navigation: "Primary navigation",
    homeLink: "OpenKara home",
    features: "Features",
    workflow: "Workflow",
    download: "Download",
    themeDark: "Switch to dark theme",
    themeLight: "Switch to light theme",
    menuOpen: "Open navigation menu",
    menuClose: "Close navigation menu",
    product: "Product",
    legal: "Legal",
    source: "Source code",
    changelog: "Changelog",
    license: "AGPL-3.0 License",
    faq: "FAQ",
    support: "Support",
    privacy: "Privacy Policy",
    terms: "Terms of Service",
  },
  "zh-CN": {
    skipToMain: "跳至主要内容",
    navigation: "主导航",
    homeLink: "OpenKara 首页",
    features: "功能",
    workflow: "流程",
    download: "下载",
    themeDark: "切换到深色主题",
    themeLight: "切换到浅色主题",
    menuOpen: "打开导航菜单",
    menuClose: "关闭导航菜单",
    product: "产品",
    legal: "法律",
    source: "源代码",
    changelog: "更新日志",
    license: "AGPL-3.0 许可证",
    faq: "常见问题",
    support: "支持",
    privacy: "隐私政策",
    terms: "服务条款",
  },
} as const;

/** Private mode and a full quota make localStorage throw; the choice still applies for this visit. */
function remember(key: string, value: string) {
  try {
    localStorage.setItem(key, value);
  } catch {
    // The page works without remembering the choice.
  }
}

/**
 * The page's theme: the visitor's last choice, else the system's. The inline
 * script in each page's head sets the same one before the first paint.
 */
export function useSiteTheme() {
  const [theme, setTheme] = useState(
    () => document.documentElement.dataset.theme as SiteTheme,
  );
  useLayoutEffect(() => {
    document.documentElement.dataset.theme = theme;
    document
      .querySelector('meta[name="theme-color"]')
      ?.setAttribute("content", theme === "dark" ? "#08090a" : "#f7f7f5");
  }, [theme]);
  const toggleTheme = () => {
    const next = theme === "dark" ? "light" : "dark";
    remember("openkara-site-theme", next);
    setTheme(next);
  };
  return { theme, toggleTheme };
}

/** Keeps the language for the next visit, which may start on another page. */
export function useDocumentLanguage(language: SiteLanguage, title: string) {
  useLayoutEffect(() => {
    document.documentElement.lang = language;
    document.title = title;
    remember("openkara-site-language", language);
  }, [language, title]);
}
