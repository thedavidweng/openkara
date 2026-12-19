import type { SiteLanguage } from "../document-route";

export interface BreadcrumbItem {
  label: string;
  href?: string;
}

const BREADCRUMB_LABELS: Record<SiteLanguage, string> = {
  en: "Breadcrumb",
  "zh-CN": "面包屑导航",
};

interface BreadcrumbProps {
  items: BreadcrumbItem[];
  language: SiteLanguage;
}

export function Breadcrumb({ items, language }: BreadcrumbProps) {
  return (
    <nav
      className="document-breadcrumb"
      aria-label={BREADCRUMB_LABELS[language]}
    >
      <ol>
        {items.map((item, index) => {
          const isCurrent = index === items.length - 1;
          return (
            <li key={`${item.label}-${index}`}>
              {index > 0 && (
                <span
                  className="document-breadcrumb-separator"
                  aria-hidden="true"
                >
                  /
                </span>
              )}
              {isCurrent || !item.href ? (
                <span aria-current={isCurrent ? "page" : undefined}>
                  {item.label}
                </span>
              ) : (
                <a href={item.href}>{item.label}</a>
              )}
            </li>
          );
        })}
      </ol>
    </nav>
  );
}
