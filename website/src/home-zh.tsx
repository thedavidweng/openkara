import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { LandingPage } from "./LandingPage";
import "./site.css";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <LandingPage language="zh-CN" />
  </StrictMode>,
);
