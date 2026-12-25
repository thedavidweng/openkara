import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { DocumentPage } from "./DocumentPage";
import { getDocumentRoute } from "./document-route";
import "./site.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <DocumentPage {...getDocumentRoute(location.pathname)} />
  </StrictMode>,
);
