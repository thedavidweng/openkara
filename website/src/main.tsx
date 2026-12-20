import React, { useEffect } from "react";
import ReactDOM from "react-dom/client";
import { DocumentPage } from "./DocumentPage";
import { getDocumentRoute } from "./document-route";
import { LandingPage } from "./LandingPage";
import "./site.css";

const documentRoute = getDocumentRoute(window.location.pathname);

function RootApp() {
  useEffect(() => {
    const rawHash = window.location.hash.slice(1);
    if (!rawHash) return;

    let targetId = rawHash;
    try {
      targetId = decodeURIComponent(rawHash);
    } catch {
      // Fall back to the raw fragment when percent-decoding fails.
    }

    const target = document.getElementById(targetId);
    if (target) {
      target.scrollIntoView({ behavior: "auto" });
    }
  }, []);

  return documentRoute ? <DocumentPage {...documentRoute} /> : <LandingPage />;
}

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <RootApp />
  </React.StrictMode>,
);
