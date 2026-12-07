import { notifyError } from "@/lib/errors";
import { onlinePreviewQueueId } from "@/playback";
import {
  emptyBrowse,
  message,
  type CatalogSliceContext,
  type CatalogState,
  type RegistryActions,
} from "./types";

export function createRegistrySlice(context: CatalogSliceContext): {
  initialState: Pick<
    CatalogState,
    | "sourcesSupported"
    | "sources"
    | "sourcesStatus"
    | "sourcesError"
    | "registries"
    | "registriesStatus"
    | "registriesError"
    | "registryLink"
    | "market"
    | "marketStatus"
    | "marketError"
    | "videoItems"
    | "previewItems"
    | "youtubeLinkOpen"
  >;
  actions: RegistryActions;
} {
  const store = context.store;
  const set = store.setState;
  const get = store.getState;
  const backend = context.backend;
  const { generation, invalidate, patch } = context.browse;
  let supportCheck: Promise<boolean> | null = null;
  const actions: RegistryActions = {
    loadSourcesSupport: async () => {
      const known = get().sourcesSupported;
      if (known !== null) return known;
      supportCheck ??= backend.catalog
        .streamingSourcesSupported()
        .catch(() => false)
        .then((supported) => {
          supportCheck = null;
          set({ sourcesSupported: supported });
          return supported;
        });
      return supportCheck;
    },
    applySources: (sources) => {
      for (const source of sources) get().applySource(source);
    },
    applySource: (source) => {
      const previous = get().sources.find(
        (item) => item.source_id === source.source_id,
      );
      if (
        previous &&
        (!source.installed_version ||
          (!source.enabled && previous.enabled) ||
          source.state === "unavailable" ||
          source.state === "update_required")
      ) {
        invalidate(source.source_id);
        patch(source.source_id, emptyBrowse());
      }
      set((state) => ({
        sources: state.sources.some(
          (item) => item.source_id === source.source_id,
        )
          ? state.sources.map((item) =>
              item.source_id === source.source_id ? source : item,
            )
          : [...state.sources, source],
      }));
    },
    loadSources: async (refresh = false) => {
      const current = generation("_host", "sources");
      set({ sourcesStatus: "loading", sourcesError: null });
      try {
        const sources = await (refresh
          ? backend.catalog.refreshStreamingSources()
          : backend.catalog.listStreamingSources());
        if (!current()) return;
        get().applySources(sources);
        set({ sourcesStatus: "ready" });
      } catch (error) {
        if (current())
          set({ sourcesStatus: "error", sourcesError: message(error) });
      }
    },
    applyRegistries: (registries) =>
      set({ registries, registriesStatus: "ready", registriesError: null }),
    applyMarket: (market) =>
      set({ market, marketStatus: "ready", marketError: null }),
    loadRegistries: async () => {
      const current = generation("_host", "registries");
      set({ registriesStatus: "loading", registriesError: null });
      try {
        const registries = await backend.catalog.listSourceRegistries();
        if (current()) get().applyRegistries(registries);
      } catch (error) {
        if (current())
          set({ registriesStatus: "error", registriesError: message(error) });
      }
    },
    receiveRegistryLinks: async () => {
      try {
        const links = await backend.catalog.takeSourceRegistryLinks();
        if (links.length === 0) return false;
        const latest = links[links.length - 1];
        set({ registryLink: latest });
        return true;
      } catch (error) {
        notifyError(error);
        return false;
      }
    },
    clearRegistryLink: () => set({ registryLink: null }),
    loadMarket: async () => {
      const current = generation("_host", "market");
      set({ marketStatus: "loading", marketError: null });
      try {
        const market = await backend.catalog.listSourceMarket();
        if (current()) get().applyMarket(market);
      } catch (error) {
        if (current())
          set({ marketStatus: "error", marketError: message(error) });
      }
    },
    setYoutubeLinkOpen: (youtubeLinkOpen) => set({ youtubeLinkOpen }),
    rememberVideoItems: (items) =>
      set((state) => ({
        videoItems: {
          ...state.videoItems,
          ...Object.fromEntries(items.map((item) => [item.id, item])),
        },
      })),
    getVideoItem: (id) => get().videoItems[id],
    rememberPreviewTracks: (tracks) =>
      set((state) => ({
        previewItems: {
          ...state.previewItems,
          ...Object.fromEntries(
            tracks.map((track) => {
              const id = onlinePreviewQueueId(
                track.source_id,
                track.remote_track_id,
              );
              return [id, { ...track, id }];
            }),
          ),
        },
      })),
  };
  return {
    initialState: {
      sourcesSupported: null,
      sources: [],
      sourcesStatus: "idle",
      sourcesError: null,
      registries: [],
      registriesStatus: "idle",
      registriesError: null,
      registryLink: null,
      market: [],
      marketStatus: "idle",
      marketError: null,
      videoItems: {},
      previewItems: {},
      youtubeLinkOpen: false,
    },
    actions,
  };
}
