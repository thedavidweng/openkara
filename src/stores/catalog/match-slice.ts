import { notifyError } from "@/lib/errors";
import type { StreamingTrack } from "@/types/ipc";
import {
  canMatchInPlaylist,
  trackKey,
  type CatalogSliceContext,
  type CatalogState,
  type MatchActions,
  type PlaylistMatchFailure,
  type PlaylistMatchRow,
  type PlaylistMatchState,
} from "./types";

const MATCH_SEARCH_CONCURRENCY = 3;

export function createMatchSlice(context: CatalogSliceContext): {
  initialState: Pick<CatalogState, "playableMatch" | "playlistMatch">;
  actions: MatchActions;
} {
  const store = context.store;
  const set = store.setState;
  const get = store.getState;
  const backend = context.backend;
  const { browse, generation } = context.browse;
  const { importMatch, importFinished, rememberMatch } = context.imports;
  let matchAborted = false;
  const patchMatch = (update: Partial<PlaylistMatchState>) =>
    store.setState((state) =>
      state.playlistMatch
        ? { playlistMatch: { ...state.playlistMatch, ...update } }
        : {},
    );
  const songOf = (track: StreamingTrack) => {
    const state = store.getState().trackStates[trackKey(track)];
    return (
      (state?.kind === "imported" && state.song_id) ||
      track.library_song_id ||
      null
    );
  };
  /** Returns the name of the Playlist that received the songs, or null. */
  const addMatchedSongsToPlaylist = async (
    match: PlaylistMatchState,
    matchedSongs: string[],
  ) => {
    const existing = await backend.catalog.streamingPlaylistLibraryId(
      match.sourceId,
      match.remoteId,
    );
    if (existing) {
      const [playlists, present] = await Promise.all([
        backend.playlist.listPlaylists(),
        backend.playlist.getPlaylistSongs(existing),
      ]);
      const have = new Set(present.map((song) => song.song_hash));
      const missing = matchedSongs.filter((song) => !have.has(song));
      if (missing.length > 0)
        await backend.playlist.addSongsToPlaylist(existing, missing);
      return playlists.find((item) => item.id === existing)?.name ?? match.name;
    }
    const matchedFor = new Map(
      match.rows.flatMap((row) => {
        const chosen = row.options.find((o) => trackKey(o) === row.choice);
        const song = chosen && songOf(chosen);
        return song ? [[trackKey(row.original), song] as const] : [];
      }),
    );
    const ordered = [
      ...new Set(
        (browse(match.sourceId).playlistDetail?.tracks ?? []).flatMap(
          (track) => {
            const song = matchedFor.get(trackKey(track)) ?? songOf(track);
            return song ? [song] : [];
          },
        ),
      ),
    ];
    if (ordered.length === 0) return null;
    const created = await backend.playlist.createPlaylist(match.name);
    await backend.playlist.addSongsToPlaylist(created.id, ordered);
    return created.name;
  };
  const actions: MatchActions = {
    findPlayableMatch: async (original) => {
      const current = generation("_host", "playable-match");
      set({ playableMatch: { original, status: "loading", candidates: [] } });
      try {
        const { remembered, candidates } =
          await backend.catalog.findPlayableMatches(
            original.source_id,
            original.remote_track_id,
          );
        if (!current()) return;
        if (remembered) {
          set({ playableMatch: null });
          await importMatch(
            original,
            remembered.source_id,
            remembered.remote_track_id,
            original.title,
          );
          return;
        }
        set({ playableMatch: { original, status: "ready", candidates } });
      } catch (error) {
        if (current()) {
          set({ playableMatch: null });
          notifyError(error);
        }
      }
    },
    confirmPlayableMatch: async (candidate) => {
      const original = get().playableMatch?.original;
      if (!original) return;
      generation("_host", "playable-match");
      set({ playableMatch: null });
      try {
        await backend.catalog.rememberPlayableMatch(
          original.source_id,
          original.remote_track_id,
          candidate.source_id,
          candidate.remote_track_id,
        );
      } catch (error) {
        notifyError(error);
        return;
      }
      await importMatch(
        original,
        candidate.source_id,
        candidate.remote_track_id,
        candidate.title,
      );
    },
    closePlayableMatch: () => {
      generation("_host", "playable-match");
      set({ playableMatch: null });
    },
    findPlaylistMatches: async () => {
      const sourceId = get().activeSourceId ?? "";
      const detail = browse(sourceId).playlistDetail;
      if (!detail || get().importRun?.phase === "running") return;
      const matchable = detail.tracks.filter((track) =>
        canMatchInPlaylist(get().sources, track, get().trackStates),
      );
      if (matchable.length === 0) return;
      const current = generation("_host", "playlist-match");
      set({
        playlistMatch: {
          sourceId,
          remoteId: detail.remote_id,
          name: detail.name,
          phase: "searching",
          searched: 0,
          searchTotal: matchable.length,
          rows: [],
          addToPlaylist: true,
          finishedBefore: 0,
          importTotal: 0,
          cancelling: false,
          imported: 0,
          playlistName: null,
          failures: [],
        },
      });
      const search = async (
        original: StreamingTrack,
      ): Promise<PlaylistMatchRow> => {
        const none = {
          original,
          options: [],
          rememberedKey: null,
          choice: null,
        };
        try {
          const { remembered, candidates } =
            await backend.catalog.findPlayableMatches(
              original.source_id,
              original.remote_track_id,
            );
          if (!remembered)
            return {
              original,
              options: candidates,
              rememberedKey: null,
              choice: candidates[0] ? trackKey(candidates[0]) : null,
            };
          const [track] = await backend.catalog.getStreamingTracks(
            remembered.source_id,
            [remembered.remote_track_id],
          );
          return track
            ? {
                original,
                options: [track],
                rememberedKey: trackKey(track),
                choice: trackKey(track),
              }
            : none;
        } catch {
          return none;
        }
      };
      const rows: PlaylistMatchRow[] = [];
      let next = 0;
      const worker = async () => {
        while (next < matchable.length && current()) {
          const index = next++;
          rows[index] = await search(matchable[index]);
          if (current())
            patchMatch({ searched: (get().playlistMatch?.searched ?? 0) + 1 });
        }
      };
      await Promise.all(
        Array.from({ length: MATCH_SEARCH_CONCURRENCY }, worker),
      );
      if (current()) patchMatch({ phase: "review", rows });
    },
    setPlaylistMatchChoice: (index, choice) => {
      const rows = get().playlistMatch?.rows;
      if (!rows?.[index]) return;
      patchMatch({
        rows: rows.map((row, i) => (i === index ? { ...row, choice } : row)),
      });
    },
    setPlaylistMatchAddToPlaylist: (addToPlaylist) =>
      patchMatch({ addToPlaylist }),
    confirmPlaylistMatches: async () => {
      const match = get().playlistMatch;
      if (!match || match.phase !== "review") return;
      const chosen = match.rows.flatMap((row) => {
        const candidate = row.options.find((o) => trackKey(o) === row.choice);
        return candidate ? [{ row, candidate }] : [];
      });
      if (chosen.length === 0) return;
      matchAborted = false;
      patchMatch({
        phase: "importing",
        importTotal: chosen.length,
        finishedBefore: 0,
        cancelling: false,
      });
      try {
        for (const { row, candidate } of chosen)
          if (row.rememberedKey !== row.choice)
            await backend.catalog.rememberPlayableMatch(
              row.original.source_id,
              row.original.remote_track_id,
              candidate.source_id,
              candidate.remote_track_id,
            );
      } catch (error) {
        patchMatch({ phase: "review" });
        notifyError(error);
        return;
      }
      const failures: PlaylistMatchFailure[] = match.rows.flatMap((row) =>
        row.choice
          ? []
          : [
              {
                title: row.original.title,
                artist: row.original.artist,
                reason: row.options.length ? "skipped" : "noCandidate",
                refusal: null,
              },
            ],
      );
      const bySource = new Map<string, typeof chosen>();
      for (const item of chosen)
        bySource.set(item.candidate.source_id, [
          ...(bySource.get(item.candidate.source_id) ?? []),
          item,
        ]);
      let imported = 0;
      let finished = 0;
      for (const [sourceId, items] of bySource) {
        if (matchAborted) {
          for (const { row } of items)
            failures.push({
              title: row.original.title,
              artist: row.original.artist,
              reason: "cancelled",
              refusal: null,
            });
          continue;
        }
        for (const { row, candidate } of items)
          rememberMatch(trackKey(candidate), trackKey(row.original));
        patchMatch({ finishedBefore: finished });
        await get().importTracks(
          items.map(({ candidate }) => candidate.remote_track_id),
          null,
          match.name,
          sourceId,
        );
        await importFinished();
        finished += items.length;
        imported += get().importRun?.imported ?? 0;
        for (const failure of get().importFailures)
          failures.push({
            title: failure.title,
            artist: failure.artist,
            reason: failure.reason,
            refusal: failure.refusal,
          });
      }
      let playlistName: string | null = null;
      if (match.addToPlaylist && imported > 0) {
        try {
          const songs = chosen.flatMap(({ candidate }) => {
            const song = songOf(candidate);
            return song ? [song] : [];
          });
          playlistName = await addMatchedSongsToPlaylist(match, songs);
        } catch (error) {
          notifyError(error);
        }
      }
      patchMatch({ phase: "done", imported, playlistName, failures });
    },
    cancelPlaylistMatchImport: async () => {
      matchAborted = true;
      patchMatch({ cancelling: true });
      await get().cancelImport();
    },
    closePlaylistMatch: () => {
      if (get().playlistMatch?.phase === "importing") return;
      generation("_host", "playlist-match");
      set({ playlistMatch: null });
    },
  };
  return {
    initialState: { playableMatch: null, playlistMatch: null },
    actions,
  };
}
