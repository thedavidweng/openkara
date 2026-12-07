import type { Backend } from "./types";

let activeDefaultBackend: Backend | null = null;

export function setDefaultBackend(backend: Backend): void {
  activeDefaultBackend = backend;
}

export function getDefaultBackend(): Backend {
  if (!activeDefaultBackend) {
    throw new Error(
      "No default Backend configured. Call setDefaultBackend(...) at host startup or pass a Backend explicitly.",
    );
  }
  return activeDefaultBackend;
}

type BackendMethod = (this: object, ...args: unknown[]) => unknown;

function createNamespaceProxy<Namespace extends keyof Backend>(
  namespace: Namespace,
): Backend[Namespace] {
  const methods = new Map<PropertyKey, BackendMethod>();

  return new Proxy({} as Backend[Namespace], {
    get(_target, property) {
      const cached = methods.get(property);
      if (cached) {
        return cached;
      }

      const forwarder: BackendMethod = (...args) => {
        const targetNamespace = getDefaultBackend()[namespace] as object;
        const method = Reflect.get(targetNamespace, property) as BackendMethod;
        return Reflect.apply(method, targetNamespace, args);
      };
      methods.set(property, forwarder);
      return forwarder;
    },
  });
}

export const defaultBackend: Backend = {
  playback: createNamespaceProxy("playback"),
  library: createNamespaceProxy("library"),
  librarySetup: createNamespaceProxy("librarySetup"),
  remoteRepository: createNamespaceProxy("remoteRepository"),
  settings: createNamespaceProxy("settings"),
  lyrics: createNamespaceProxy("lyrics"),
  separation: createNamespaceProxy("separation"),
  maintenance: createNamespaceProxy("maintenance"),
  playlist: createNamespaceProxy("playlist"),
  cdg: createNamespaceProxy("cdg"),
  catalog: createNamespaceProxy("catalog"),
};
