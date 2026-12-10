// oxlint-disable react/only-export-components
import { createContext, useContext, type ReactNode } from "react";
import { browserPlatform } from "./browser";
import type { PlatformHost } from "./types";

export const PlatformContext = createContext<PlatformHost>(browserPlatform);

export function PlatformProvider({
  platform,
  children,
}: {
  platform: PlatformHost;
  children: ReactNode;
}) {
  return (
    <PlatformContext.Provider value={platform}>
      {children}
    </PlatformContext.Provider>
  );
}

export function usePlatform(): PlatformHost {
  return useContext(PlatformContext);
}

let defaultPlatform = browserPlatform;

export function getDefaultPlatform(): PlatformHost {
  return defaultPlatform;
}

export function setDefaultPlatform(host: PlatformHost): void {
  defaultPlatform = host;
}
