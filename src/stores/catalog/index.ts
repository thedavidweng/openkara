import { create } from "zustand";
import { defaultBackend, type Backend } from "@/lib/backend";
import { createBrowseSlice } from "./browse-slice";
import { createImportSlice } from "./import-slice";
import { createMatchSlice } from "./match-slice";
import { createRegistrySlice } from "./registry-slice";
import type {
  CatalogSliceContext,
  CatalogState,
  CatalogStore,
  CatalogStoreHandle,
} from "./types";

export function createCatalogStore(
  backend: Backend = defaultBackend,
): CatalogStore {
  let store!: CatalogStore;
  const handle: CatalogStoreHandle = {
    getState: () => store.getState(),
    setState: (update) => store.setState(update),
    subscribe: (listener) => store.subscribe(listener),
  };
  const context = { backend, store: handle } as CatalogSliceContext;
  const browseSlice = createBrowseSlice(context);
  context.browse = browseSlice.internals;
  const registrySlice = createRegistrySlice(context);
  const importSlice = createImportSlice(context);
  context.imports = importSlice.internals;
  const matchSlice = createMatchSlice(context);

  store = create<CatalogState>(() => ({
    ...browseSlice.initialState,
    ...registrySlice.initialState,
    ...importSlice.initialState,
    ...matchSlice.initialState,
    ...registrySlice.actions,
    ...browseSlice.actions,
    ...importSlice.actions,
    ...matchSlice.actions,
  }));
  return store;
}

export const useCatalogStore = createCatalogStore();
export * from "./types";
