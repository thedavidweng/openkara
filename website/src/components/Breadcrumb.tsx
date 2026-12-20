import type { SiteLanguage } from "../document-route";
import { SITE_CHROME } from "../site-locale";

export interface BreadcrumbItem {
  label: string;
  href?: string;
}

interface BreadcrumbProps {
  items: BreadcrumbItem[];
  language: SiteLanguage;
}

export function Breadcrumb({ items, language }: BreadcrumbProps) {
  return (
    <nav
      className="document-breadcrumb"
      aria-label={SITE_CHROME[language].breadcrumb}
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
