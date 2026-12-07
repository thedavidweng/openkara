import React from "react";
import ReactDOM from "react-dom/client";
import "@/lib/i18n";
import App from "./App";
import { BackendProvider, setDefaultBackend } from "@/lib/backend";
import { tauriBackend } from "@/lib/backend/tauri-backend";
import { PlatformProvider, setDefaultPlatform } from "@/platform";
import { tauriPlatform } from "@/platform/tauri";
import { ErrorBoundary } from "@/components/ErrorBoundary";
import { TooltipProvider } from "@/components/Overlay/Tooltip";
import { FullscreenPlayerView } from "@/components/Player/FullscreenPlayerView";
import { applyShellDocumentMarker } from "@/runtime/shell-document";
import "@/styles/globals.css";

const isFullscreenPlayer =
  new URLSearchParams(window.location.search).get("mode") ===
  "fullscreen-player";

applyShellDocumentMarker();
setDefaultPlatform(tauriPlatform);
setDefaultBackend(tauriBackend);

ReactDOM.createRoot(document.getElementById("root") as HTMLElement).render(
  <React.StrictMode>
    <PlatformProvider platform={tauriPlatform}>
      <BackendProvider backend={tauriBackend}>
        <ErrorBoundary>
          <TooltipProvider>
            {isFullscreenPlayer ? <FullscreenPlayerView /> : <App />}
          </TooltipProvider>
        </ErrorBoundary>
      </BackendProvider>
    </PlatformProvider>
  </React.StrictMode>,
);
