import { createContext, useContext } from "react";
import { defaultBackend } from "./default-backend";
import type { Backend } from "./types";

export const BackendContext = createContext<Backend>(defaultBackend);

export function useBackend(): Backend {
  return useContext(BackendContext);
}
