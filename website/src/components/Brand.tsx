import { withBase, type SiteLanguage } from "../document-route";
import { SITE_CHROME } from "../site-locale";

export function Brand({ language }: { language: SiteLanguage }) {
  return (
    <a
      className="brand"
      href={withBase("/")}
      aria-label={SITE_CHROME[language].homeLink}
    >
      <img
        src={withBase("/img/favicon-96x96.png")}
        alt=""
        width={32}
        height={32}
      />
      OpenKara
    </a>
  );
}
