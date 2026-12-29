export type SiteLanguage = "en" | "zh-CN";
export type DocumentSlug = "faq" | "privacy" | "support" | "terms";

export interface DocumentRoute {
  language: SiteLanguage;
  slug: DocumentSlug;
}

/**
 * Prefix a root-absolute path with the Vite base. The site is served at the
 * domain root, so production `BASE_URL` is `/`, the same as dev.
 */
export function withBase(path: string): string {
  if (!path.startsWith("/")) return path;
  return `${import.meta.env.BASE_URL}${path.slice(1)}`;
}

export function documentHref(language: SiteLanguage, slug: DocumentSlug) {
  return withBase(language === "zh-CN" ? `/zh/${slug}/` : `/${slug}/`);
}

/** Reads /faq/ or /zh/faq/, the only shapes the document pages are served at. */
export function getDocumentRoute(pathname: string): DocumentRoute {
  const segments = pathname.split("/").filter(Boolean);
  return {
    language: segments[0] === "zh" ? "zh-CN" : "en",
    slug: segments.at(-1) as DocumentSlug,
  };
}
