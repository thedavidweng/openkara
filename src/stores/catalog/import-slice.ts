import { notifyError } from "@/lib/errors";
import { onlinePreviewQueueId } from "@/playback";
import type {
  StreamingImportFailure,
  StreamingImportProgress,
  StreamingTrack,
} from "@/types/ipc";
import {
  terminal,
  type CatalogImportInternals,
  type CatalogSliceContext,
  type CatalogState,
  type ImportActions,
} from "./types";

export function createImportSlice(context: CatalogSliceContext): {
  initialState: Pick<
    CatalogState,
    | "importFailures"
    | "pendingConflict"
    | "trackStates"
    | "importRun"
    | "activeImportIds"
  >;
  internals: CatalogImportInternals;
  actions: ImportActions;
} {
  const store = context.store;
  const set = store.setState;
  const get = store.getState;
  const backend = context.backend;
  const { browse, findTrack } = context.browse;
  /** Candidate queue id to the original queue id it stands in for. */
  const matchedOriginals = new Map<string, string>();
  const count = (
    id: string,
    ids: string[],
    states: CatalogState["trackStates"],
  ) => {
    let imported = 0,
      skipped = 0;
    for (const remote of ids) {
      const kind = states[onlinePreviewQueueId(id, remote)]?.kind;
      if (kind === "imported") imported++;
      if (kind === "skipped" || kind === "failed") skipped++;
    }
    return { imported, skipped, completed: imported + skipped };
  };
  const applyProgress = (
    progress: StreamingImportProgress,
    jobId: string | null,
  ) => {
    const state = store.getState(),
      run = state.importRun;
    if (
      !run ||
      run.phase !== "running" ||
      run.jobId !== jobId ||
      progress.source_id !== run.sourceId
    )
      return;
    if (progress.status === "awaiting_decision") {
      store.setState({
        pendingConflict: progress.conflict,
        importFailures: progress.failed,
      });
      return;
    }
    const states = { ...state.trackStates };
    for (const remote of state.activeImportIds) {
      const key = onlinePreviewQueueId(run.sourceId, remote);
      if (terminal(states[key])) continue;
      const failure = progress.failed.find(
        (item) => item.remote_track_id === remote,
      );
      states[key] = failure
        ? failure.refusal
          ? { kind: "skipped", refusal: failure.refusal }
          : { kind: "failed", reason: failure.reason }
        : { kind: "imported", song_id: "" };
    }
    for (const [candidate, original] of matchedOriginals) {
      if (states[candidate]?.kind === "imported")
        states[original] = states[candidate];
      if (terminal(states[candidate])) matchedOriginals.delete(candidate);
    }
    store.setState({
      trackStates: states,
      pendingConflict: null,
      importFailures: progress.failed,
      activeImportIds: [],
      importRun: {
        ...run,
        imported: progress.imported_song_ids.length,
        skipped: progress.failed.length,
        completed: progress.imported_song_ids.length + progress.failed.length,
        phase: "done",
        cancelling: false,
      },
    });
  };
  const failImport = (error: unknown, jobId: string | null) => {
    const state = store.getState(),
      run = state.importRun;
    if (!run || run.phase !== "running" || run.jobId !== jobId) return;
    const states = { ...state.trackStates };
    for (const remote of state.activeImportIds) {
      const key = onlinePreviewQueueId(run.sourceId, remote);
      if (!terminal(states[key]))
        states[key] = { kind: "failed", reason: "import_failed" };
    }
    store.setState({
      trackStates: states,
      activeImportIds: [],
      pendingConflict: null,
      importRun: {
        ...run,
        ...count(run.sourceId, state.activeImportIds, states),
        phase: "done",
        cancelling: false,
      },
    });
    notifyError(error);
  };
  const importMatch = async (
    original: StreamingTrack,
    sourceId: string,
    remoteTrackId: string,
    label: string,
  ) => {
    if (store.getState().importRun?.phase === "running") return;
    matchedOriginals.set(
      onlinePreviewQueueId(sourceId, remoteTrackId),
      onlinePreviewQueueId(original.source_id, original.remote_track_id),
    );
    await store.getState().importTracks([remoteTrackId], null, label, sourceId);
  };
  const importFinished = () =>
    new Promise<void>((resolve) => {
      const done = () => store.getState().importRun?.phase !== "running";
      if (done()) return resolve();
      const unsubscribe = store.subscribe(() => {
        if (!done()) return;
        unsubscribe();
        resolve();
      });
    });
  const actions: ImportActions = {
    dismissImportRun: () => {
      if (get().importRun?.phase !== "running")
        set({ importRun: null, importFailures: [] });
    },
    importPlaylist: async () => {
      const id = get().activeSourceId ?? "";
      const initial = browse(id).playlistDetail;
      if (!initial || get().importRun?.phase === "running") return;
      await get().importTracks([], initial.remote_id, initial.name, id);
    },
    importTracks: async (ids, playlist, label, boundSource) => {
      if (
        get().importRun?.phase === "running" ||
        (ids.length === 0 && !playlist)
      )
        return;
      const sourceId = boundSource ?? get().activeSourceId ?? "";
      const jobId = crypto.randomUUID();
      const trackStates = { ...get().trackStates };
      for (const id of ids)
        trackStates[onlinePreviewQueueId(sourceId, id)] = { kind: "queued" };
      set({
        trackStates,
        activeImportIds: ids,
        importFailures: [],
        importRun: {
          sourceId,
          jobId,
          phase: "running",
          total: ids.length,
          completed: 0,
          imported: 0,
          skipped: 0,
          label:
            label ??
            (ids.length === 1 ? findTrack(sourceId, ids[0])?.title : null) ??
            null,
          cancelling: false,
        },
      });
      try {
        applyProgress(
          await backend.catalog.startStreamingImport(
            sourceId,
            ids,
            playlist ?? null,
            jobId,
          ),
          jobId,
        );
      } catch (error) {
        failImport(error, jobId);
      }
    },
    resolveConflict: async (action) => {
      const jobId = get().importRun?.jobId ?? null;
      set({ pendingConflict: null });
      try {
        applyProgress(
          await backend.catalog.continueStreamingImport(action),
          jobId,
        );
      } catch (error) {
        failImport(error, jobId);
      }
    },
    applyImportComplete: (event) => {
      const run = get().importRun;
      if (
        !run ||
        run.sourceId !== event.source_id ||
        run.jobId !== event.job_id ||
        event.progress.source_id !== event.source_id ||
        event.progress.status !== "completed"
      )
        return;
      applyProgress(event.progress, event.job_id);
    },
    applyImportEvent: (event) => {
      const state = get(),
        run = state.importRun;
      if (
        !run ||
        run.phase !== "running" ||
        run.sourceId !== event.source_id ||
        run.jobId !== event.job_id
      )
        return;
      const activeImportIds = state.activeImportIds.includes(
        event.remote_track_id,
      )
        ? state.activeImportIds
        : [...state.activeImportIds, event.remote_track_id];
      const trackStates = {
        ...state.trackStates,
        [onlinePreviewQueueId(event.source_id, event.remote_track_id)]:
          event.state,
      };
      const known = findTrack(event.source_id, event.remote_track_id);
      const failure: StreamingImportFailure | null =
        event.state.kind === "skipped"
          ? {
              remote_track_id: event.remote_track_id,
              title: event.title || known?.title || "",
              artist: event.artist || known?.artist || "",
              reason: "refusal",
              refusal: event.state.refusal,
            }
          : event.state.kind === "failed"
            ? {
                remote_track_id: event.remote_track_id,
                title: event.title || known?.title || "",
                artist: event.artist || known?.artist || "",
                reason: event.state.reason,
                refusal: null,
              }
            : null;
      set({
        trackStates,
        activeImportIds,
        importFailures: failure
          ? [
              ...state.importFailures.filter(
                (item) => item.remote_track_id !== event.remote_track_id,
              ),
              failure,
            ]
          : state.importFailures,
        importRun: {
          ...run,
          ...count(run.sourceId, activeImportIds, trackStates),
          jobId: event.job_id,
          total: event.total,
          completed: event.completed,
        },
      });
    },
    cancelImport: async () => {
      const run = get().importRun;
      if (!run || run.phase !== "running" || run.cancelling) return;
      set({ importRun: { ...run, cancelling: true } });
      try {
        await backend.catalog.cancelStreamingImport();
      } catch (error) {
        if (get().importRun?.jobId === run.jobId)
          set({ importRun: { ...run, cancelling: false } });
        notifyError(error);
      }
    },
    recoverImportJob: async () => {
      if (get().importRun) return;
      try {
        const snapshot = await backend.catalog.getStreamingImportStatus();
        if (!snapshot || snapshot.phase === "completed" || get().importRun)
          return;
        const trackStates = { ...get().trackStates };
        for (const track of snapshot.tracks)
          trackStates[
            onlinePreviewQueueId(snapshot.source_id, track.remote_track_id)
          ] = track.state;
        const ids = snapshot.tracks.map((track) => track.remote_track_id);
        set({
          trackStates,
          activeImportIds: ids,
          importRun: {
            sourceId: snapshot.source_id,
            jobId: snapshot.job_id,
            phase: "running",
            ...count(snapshot.source_id, ids, trackStates),
            total: snapshot.total,
            completed: snapshot.completed,
            label: null,
            cancelling: false,
          },
        });
        if (snapshot.phase === "awaiting_decision")
          applyProgress(
            await backend.catalog.continueStreamingImport("cancel"),
            snapshot.job_id,
          );
      } catch (error) {
        notifyError(error);
      }
    },
  };
  return {
    initialState: {
      importFailures: [],
      pendingConflict: null,
      trackStates: {},
      importRun: null,
      activeImportIds: [],
    },
    internals: {
      importMatch,
      importFinished,
      rememberMatch: (candidateKey, originalKey) =>
        matchedOriginals.set(candidateKey, originalKey),
    },
    actions,
  };
}
