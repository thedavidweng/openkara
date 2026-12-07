import { notifyError } from "@/lib/errors";
import type { AuthChallenge } from "@/types/ipc";
import {
  emptyBrowse,
  message,
  sourceAllows,
  sourceReady,
  type BrowseActions,
  type CatalogBrowseInternals,
  type CatalogSliceContext,
  type CatalogState,
  type GlobalSearchSection,
  type SourceBrowseState,
} from "./types";

export function createBrowseSlice(context: CatalogSliceContext): {
  initialState: Pick<
    CatalogState,
    | keyof SourceBrowseState
    | "activeView"
    | "activeSourceId"
    | "sourceStates"
    | "globalSearch"
  >;
  internals: CatalogBrowseInternals;
  actions: BrowseActions;
} {
  const store = context.store;
  const set = store.setState;
  const get = store.getState;
  const backend = context.backend;
  const generations = new Map<string, number>();
  /** Candidate queue id to the original queue id it stands in for. */
  const authTimers = new Map<string, ReturnType<typeof setTimeout>>();
  const generation = (id: string, operation: string) => {
    const key = `${id}:${operation}`;
    const next = (generations.get(key) ?? 0) + 1;
    generations.set(key, next);
    return () => generations.get(key) === next;
  };
  const invalidate = (id: string) => {
    for (const key of generations.keys())
      if (key.startsWith(`${id}:`))
        generations.set(key, (generations.get(key) ?? 0) + 1);
    clearTimeout(authTimers.get(id));
    authTimers.delete(id);
  };
  const browse = (id: string): SourceBrowseState =>
    Object.prototype.hasOwnProperty.call(store.getState().sourceStates, id)
      ? store.getState().sourceStates[id]
      : emptyBrowse();
  const patch = (id: string, update: Partial<SourceBrowseState>) =>
    store.setState((state) => {
      const next = { ...browse(id), ...update };
      return {
        sourceStates: Object.assign(
          Object.create(null) as Record<string, SourceBrowseState>,
          state.sourceStates,
          { [id]: next },
        ),
        ...(state.activeView !== "library" &&
        (state.activeSourceId ?? "") === id
          ? next
          : {}),
      };
    });
  const activePatch = (update: Partial<SourceBrowseState>) =>
    patch(store.getState().activeSourceId ?? "", update);
  const fail = (id: string, operation: string, error: unknown) => {
    const old = browse(id);
    patch(id, { errors: { ...old.errors, [operation]: message(error) } });
    if (
      typeof error === "object" &&
      error !== null &&
      "code" in error &&
      ["streaming_session_expired", "session_expired"].includes(
        String(error.code),
      )
    ) {
      invalidate(id);
      patch(id, {
        ...emptyBrowse(),
        sessionStatus: "ready",
        session: {
          source_id: id,
          signed_in: false,
          expired: true,
          display_name: null,
        },
      });
    }
  };
  const findTrack = (id: string, remote: string) => {
    const state = browse(id);
    return [
      ...state.liked,
      ...state.searchResults,
      ...(store.getState().globalSearch.sections[id]?.tracks ?? []),
      ...Object.values(state.playlistDetails).flatMap(
        (detail) => detail.tracks,
      ),
    ].find((track) => track.remote_track_id === remote);
  };
  const poll = async (
    id: string,
    challenge: AuthChallenge,
    current: () => boolean,
  ) => {
    if (!current() || browse(id).challenge?.challenge !== challenge.challenge)
      return;
    try {
      const result = await backend.catalog.pollStreamingSignIn(
        id,
        challenge.challenge,
      );
      if (!current()) return;
      if (result.state === "complete" && result.session) {
        store.getState().acceptSignIn({ ...result.session, source_id: id });
        return;
      }
      if (result.state === "pending") {
        authTimers.set(
          id,
          setTimeout(
            () => void poll(id, challenge, current),
            Math.max(
              250,
              result.poll_after_ms ?? challenge.poll_after_ms ?? 1000,
            ),
          ),
        );
      } else
        patch(id, {
          challenge: null,
          errors: { ...browse(id).errors, auth: result.state },
        });
    } catch (error) {
      if (current()) {
        patch(id, { challenge: null, authStatus: "idle" });
        fail(id, "auth", error);
      }
    }
  };
  const setSection = (
    id: string,
    query: string,
    update: Partial<GlobalSearchSection>,
  ) =>
    store.setState(({ globalSearch }) =>
      globalSearch.query === query && globalSearch.sections[id]
        ? {
            globalSearch: {
              query,
              sections: {
                ...globalSearch.sections,
                [id]: { ...globalSearch.sections[id], ...update },
              },
            },
          }
        : {},
    );
  const searchSection = async (
    id: string,
    query: string,
    cursor: string | null,
  ) => {
    const { sources, globalSearch } = store.getState();
    const source = sources.find((item) => item.source_id === id);
    if (!sourceAllows(source, "search", browse(id).session)) {
      setSection(id, query, { status: "signed_out" });
      return;
    }
    const current = generation(id, "global-search");
    const before = globalSearch.sections[id]?.tracks ?? [];
    setSection(id, query, { status: "loading" });
    try {
      const page = await backend.catalog.searchStreamingSource(
        id,
        query,
        cursor,
      );
      if (current())
        setSection(id, query, {
          status: "ready",
          tracks: cursor ? [...before, ...page.tracks] : page.tracks,
          cursor: page.next_cursor,
        });
    } catch (error) {
      if (current()) {
        setSection(id, query, { status: "error" });
        fail(id, "search", error);
      }
    }
  };
  const actions: BrowseActions = {
    setActiveView: () =>
      set({ activeView: "library", activeSourceId: null, ...emptyBrowse() }),
    setActiveSource: (activeSourceId) =>
      set({
        activeView: "streaming",
        activeSourceId,
        ...browse(activeSourceId),
      }),
    setBrowserTab: (browserTab) =>
      activePatch({ browserTab, selected: new Set(), selecting: false }),
    setHideUnavailable: (hideUnavailable) => activePatch({ hideUnavailable }),
    setSelection: (selected) => activePatch({ selected }),
    setSelecting: (selecting) =>
      activePatch({ selecting, selected: new Set() }),
    closePlaylist: () =>
      activePatch({
        playlistDetail: null,
        selectedPlaylistId: null,
        playlistDetailStatus: "idle",
        selected: new Set(),
        selecting: false,
      }),
    setSearchDraft: (searchDraft) => activePatch({ searchDraft }),
    clearSearch: () => {
      generation(get().activeSourceId ?? "", "search");
      activePatch({
        searchQuery: "",
        searchDraft: "",
        searchResults: [],
        searchCursor: null,
        searchStatus: "idle",
        browserTab: "playlists",
        selected: new Set(),
      });
    },
    setSignInError: (id, challenge, signInError) => {
      const source = get().sources.find((item) => item.source_id === id);
      if (
        !source?.enabled ||
        !source.installed_version ||
        browse(id).challenge?.challenge !== challenge
      )
        return;
      generation(id, "auth");
      clearTimeout(authTimers.get(id));
      authTimers.delete(id);
      patch(id, { signInError, challenge: null, authStatus: "error" });
    },
    clearSignInError: () => activePatch({ signInError: null }),
    loadSession: async (id = get().activeSourceId ?? "") => {
      const current = generation(id, "session");
      patch(id, { sessionStatus: "loading" });
      try {
        const session = await backend.catalog.getStreamingSession(id);
        if (current())
          patch(id, {
            session: { ...session, source_id: id },
            sessionStatus: "ready",
          });
      } catch (error) {
        if (current()) {
          patch(id, { sessionStatus: "error" });
          fail(id, "session", error);
        }
      }
    },
    openSignIn: async (id = get().activeSourceId ?? "") => {
      await get().cancelSignIn(id);
      if (browse(id).challenge) return;
      const current = generation(id, "auth");
      patch(id, {
        authStatus: "loading",
        signInError: null,
        errors: { ...browse(id).errors, auth: undefined },
      });
      try {
        const challenge = await backend.catalog.openStreamingSignIn(id);
        if (!current()) {
          await backend.catalog.cancelStreamingSignIn(id, challenge.challenge);
          return;
        }
        patch(id, { challenge, authStatus: "ready" });
        authTimers.set(
          id,
          setTimeout(
            () => void poll(id, challenge, current),
            Math.max(250, challenge.poll_after_ms ?? 1000),
          ),
        );
      } catch (error) {
        if (current()) {
          patch(id, { authStatus: "error" });
          fail(id, "auth", error);
        }
      }
    },
    cancelSignIn: async (id = get().activeSourceId ?? "") => {
      const current = generation(id, "auth");
      clearTimeout(authTimers.get(id));
      const challenge = browse(id).challenge;
      if (!challenge) {
        patch(id, { authStatus: "idle" });
        return;
      }
      try {
        await backend.catalog.cancelStreamingSignIn(id, challenge.challenge);
        if (
          !current() ||
          browse(id).challenge?.challenge !== challenge.challenge
        )
          return;
        patch(id, { challenge: null, authStatus: "idle" });
      } catch (error) {
        if (
          current() &&
          browse(id).challenge?.challenge === challenge.challenge
        )
          fail(id, "auth", error);
      }
    },
    acceptSignIn: (session) => {
      if (
        !browse(session.source_id).challenge &&
        browse(session.source_id).authStatus !== "loading"
      )
        return;
      if (
        !get().sources.some(
          (source) =>
            source.source_id === session.source_id &&
            source.enabled &&
            source.installed_version,
        )
      )
        return;
      invalidate(session.source_id);
      patch(session.source_id, {
        ...emptyBrowse(),
        session,
        sessionStatus: "ready",
      });
    },
    signOut: async (id = get().activeSourceId ?? "", stopWork = false) => {
      try {
        const session = await backend.catalog.signOutStreamingSource(
          id,
          stopWork,
        );
        invalidate(id);
        patch(id, {
          ...emptyBrowse(),
          session: { ...session, source_id: id },
          sessionStatus: "ready",
        });
      } catch (error) {
        fail(id, "auth", error);
        notifyError(error);
      }
    },
    loadLiked: async (more = false) => {
      const id = get().activeSourceId ?? "",
        old = browse(id);
      if (old.likedStatus === "loading" || (more && !old.likedCursor)) return;
      const current = generation(id, "liked");
      patch(id, { likedStatus: "loading", likedLoadingMore: more });
      try {
        const page = await backend.catalog.listStreamingLikedTracks(
          id,
          more ? old.likedCursor : null,
        );
        if (current())
          patch(id, {
            liked: more ? [...old.liked, ...page.tracks] : page.tracks,
            likedCursor: page.next_cursor,
            likedStatus: "ready",
            likedLoadingMore: false,
          });
      } catch (error) {
        if (current()) {
          patch(id, { likedStatus: "error", likedLoadingMore: false });
          fail(id, "liked", error);
        }
      }
    },
    loadPlaylists: async (more = false) => {
      const id = get().activeSourceId ?? "",
        old = browse(id);
      if (old.playlistsStatus === "loading" || (more && !old.playlistsCursor))
        return;
      const current = generation(id, "playlists");
      patch(id, { playlistsStatus: "loading" });
      try {
        const page = await backend.catalog.listStreamingPlaylists(
          id,
          more ? old.playlistsCursor : null,
        );
        if (current())
          patch(id, {
            playlists: more ? [...old.playlists, ...page.items] : page.items,
            playlistsCursor: page.next_cursor,
            playlistsStatus: "ready",
          });
      } catch (error) {
        if (current()) {
          patch(id, { playlistsStatus: "error" });
          fail(id, "playlists", error);
        }
      }
    },
    openPlaylist: async (remote, more = false) => {
      const id = get().activeSourceId ?? "",
        old = browse(id),
        cached = Object.prototype.hasOwnProperty.call(
          old.playlistDetails,
          remote,
        )
          ? old.playlistDetails[remote]
          : undefined;
      if (more && !cached?.next_cursor) return;
      patch(id, {
        selectedPlaylistId: remote,
        selected: old.selectedPlaylistId === remote ? old.selected : new Set(),
        selecting: old.selectedPlaylistId === remote && old.selecting,
        playlistDetail: cached ?? null,
        playlistDetailStatus: cached && !more ? "ready" : "loading",
      });
      if (cached && !more && old.playlistDetailStatus !== "error") return;
      const current = generation(id, `playlist:${remote}`);
      try {
        const page = await backend.catalog.getStreamingPlaylist(
          id,
          remote,
          more ? (cached?.next_cursor ?? null) : null,
        );
        if (!current()) return;
        const detail = {
          ...page,
          tracks: more
            ? [...(cached?.tracks ?? []), ...page.tracks]
            : page.tracks,
        };
        patch(id, {
          playlistDetails: { ...browse(id).playlistDetails, [remote]: detail },
          ...(browse(id).selectedPlaylistId === remote
            ? { playlistDetail: detail, playlistDetailStatus: "ready" }
            : {}),
        });
      } catch (error) {
        if (current()) {
          if (browse(id).selectedPlaylistId === remote)
            patch(id, { playlistDetailStatus: "error" });
          fail(id, "playlist", error);
        }
      }
    },
    search: async (query, more = false) => {
      const id = get().activeSourceId ?? "",
        old = browse(id),
        trimmed = query.trim();
      if (!trimmed) {
        get().clearSearch();
        return;
      }
      if (more && (!old.searchCursor || old.searchStatus === "loading")) return;
      const current = generation(id, "search");
      patch(id, {
        searchQuery: trimmed,
        searchStatus: "loading",
        searchResults: more ? old.searchResults : [],
        searchCursor: more ? old.searchCursor : null,
        browserTab: "results",
        selected: more ? old.selected : new Set(),
        selecting: more && old.selecting,
      });
      try {
        const page = await backend.catalog.searchStreamingSource(
          id,
          trimmed,
          more ? old.searchCursor : null,
        );
        if (current())
          patch(id, {
            searchResults: more
              ? [...old.searchResults, ...page.tracks]
              : page.tracks,
            searchCursor: page.next_cursor,
            searchStatus: "ready",
          });
      } catch (error) {
        if (current()) {
          patch(id, { searchStatus: "error" });
          fail(id, "search", error);
        }
      }
    },
    searchEverywhere: async (query) => {
      const trimmed = query.trim();
      if (!trimmed) return;
      const candidates = get().sources.filter(
        (source) =>
          sourceReady(source) &&
          source.manifest?.capabilities.includes("search"),
      );
      set({
        activeView: "search",
        activeSourceId: null,
        ...emptyBrowse(),
        globalSearch: {
          query: trimmed,
          sections: Object.fromEntries(
            candidates.map((source) => [
              source.source_id,
              { status: "loading", tracks: [], cursor: null },
            ]),
          ),
        },
      });
      await Promise.all(
        candidates.map(async ({ source_id: id }) => {
          if (browse(id).sessionStatus === "idle") await get().loadSession(id);
          await searchSection(id, trimmed, null);
        }),
      );
    },
    searchMoreIn: async (id) => {
      const { query, sections } = get().globalSearch;
      const section = sections[id];
      if (
        !section ||
        section.status === "loading" ||
        (!section.cursor && section.status !== "error")
      )
        return;
      await searchSection(id, query, section.cursor);
    },
  };
  return {
    initialState: {
      ...emptyBrowse(),
      activeView: "library",
      activeSourceId: null,
      sourceStates: Object.create(null) as Record<string, SourceBrowseState>,
      globalSearch: { query: "", sections: {} },
    },
    internals: {
      browse,
      patch,
      activePatch,
      fail,
      findTrack,
      generation,
      invalidate,
    },
    actions,
  };
}
