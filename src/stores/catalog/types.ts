import type { StoreApi, UseBoundStore } from "zustand";
import type { Backend } from "@/lib/backend";
import { onlinePreviewQueueId } from "@/playback";
import type {
  AuthChallenge,
  CommandError,
  ImportConflictPrompt,
  ImportRefusal,
  LibraryDecisionAction,
  MarketPackage,
  PreviewQueueItem,
  RegistryStatus,
  SourceRegistryLink,
  SourceSnapshot,
  StreamingImportEvent,
  StreamingImportCompleteEvent,
  StreamingImportFailure,
  StreamingImportTrackState,
  StreamingPlaylistDetail,
  StreamingPlaylistSummary,
  StreamingSessionSnapshot,
  StreamingTrack,
  VideoQueueItem,
} from "@/types/ipc";

export type StreamingTab = "liked" | "playlists" | "results";
export type LoadStatus = "idle" | "loading" | "ready" | "error";
export interface ImportRun {
  sourceId: string;
  jobId: string | null;
  phase: "running" | "done";
  total: number;
  completed: number;
  imported: number;
  skipped: number;
  label: string | null;
  cancelling: boolean;
}
/** One source's part of a global search. */
export interface GlobalSearchSection {
  status: LoadStatus | "signed_out";
  tracks: StreamingTrack[];
  cursor: string | null;
}
export interface GlobalSearch {
  query: string;
  sections: Record<string, GlobalSearchSection>;
}
/** The open "choose a playable version" dialog for one refused track. */
export interface PlayableMatchState {
  original: StreamingTrack;
  status: "loading" | "ready";
  candidates: StreamingTrack[];
}
export interface PlaylistMatchRow {
  original: StreamingTrack;
  options: StreamingTrack[];
  /** Queue id of the option the user confirmed in an earlier session. */
  rememberedKey: string | null;
  /** Queue id of the chosen option, or null to skip the track. */
  choice: string | null;
}
export interface PlaylistMatchFailure {
  title: string;
  artist: string;
  reason: "noCandidate" | "skipped" | StreamingImportFailure["reason"];
  refusal: ImportRefusal | null;
}
/** The open "find playable versions" dialog for the loaded part of one Streaming Playlist. */
export interface PlaylistMatchState {
  sourceId: string;
  remoteId: string;
  name: string;
  phase: "searching" | "review" | "importing" | "done";
  searched: number;
  searchTotal: number;
  rows: PlaylistMatchRow[];
  addToPlaylist: boolean;
  /** Songs that earlier import jobs of this run have finished. */
  finishedBefore: number;
  importTotal: number;
  cancelling: boolean;
  imported: number;
  playlistName: string | null;
  failures: PlaylistMatchFailure[];
}
export interface SourceBrowseState {
  session: StreamingSessionSnapshot | null;
  sessionStatus: LoadStatus;
  authStatus: LoadStatus;
  liked: StreamingTrack[];
  playlists: StreamingPlaylistSummary[];
  playlistDetail: StreamingPlaylistDetail | null;
  playlistDetails: Record<string, StreamingPlaylistDetail>;
  hideUnavailable: boolean;
  searchResults: StreamingTrack[];
  browserTab: StreamingTab;
  searchQuery: string;
  searchDraft: string;
  likedStatus: LoadStatus;
  likedLoadingMore: boolean;
  playlistsStatus: LoadStatus;
  searchStatus: LoadStatus;
  playlistDetailStatus: LoadStatus;
  selectedPlaylistId: string | null;
  likedCursor: string | null;
  playlistsCursor: string | null;
  searchCursor: string | null;
  selected: Set<string>;
  selecting: boolean;
  signInError: CommandError | null;
  challenge: AuthChallenge | null;
  errors: Partial<Record<string, string>>;
}
export interface CatalogState extends SourceBrowseState {
  activeView: "library" | "streaming" | "search";
  activeSourceId: string | null;
  sourcesSupported: boolean | null;
  sources: SourceSnapshot[];
  sourceStates: Record<string, SourceBrowseState>;
  sourcesStatus: LoadStatus;
  sourcesError: string | null;
  registries: RegistryStatus[];
  registriesStatus: LoadStatus;
  registriesError: string | null;
  registryLink: SourceRegistryLink | null;
  market: MarketPackage[];
  marketStatus: LoadStatus;
  marketError: string | null;
  importFailures: StreamingImportFailure[];
  pendingConflict: ImportConflictPrompt | null;
  videoItems: Record<string, VideoQueueItem>;
  previewItems: Record<string, PreviewQueueItem>;
  trackStates: Record<string, StreamingImportTrackState>;
  importRun: ImportRun | null;
  activeImportIds: string[];
  youtubeLinkOpen: boolean;
  loadSourcesSupport: () => Promise<boolean>;
  applySources: (sources: SourceSnapshot[]) => void;
  loadSources: (refresh?: boolean) => Promise<void>;
  applySource: (source: SourceSnapshot) => void;
  applyRegistries: (registries: RegistryStatus[]) => void;
  applyMarket: (market: MarketPackage[]) => void;
  loadRegistries: () => Promise<void>;
  receiveRegistryLinks: () => Promise<boolean>;
  clearRegistryLink: () => void;
  loadMarket: () => Promise<void>;
  setActiveView: (view: "library") => void;
  setActiveSource: (sourceId: string) => void;
  setBrowserTab: (tab: StreamingTab) => void;
  setHideUnavailable: (hide: boolean) => void;
  setSelection: (selected: Set<string>) => void;
  setSelecting: (selecting: boolean) => void;
  closePlaylist: () => void;
  setSearchDraft: (draft: string) => void;
  clearSearch: () => void;
  dismissImportRun: () => void;
  setSignInError: (
    sourceId: string,
    challenge: string,
    error: CommandError,
  ) => void;
  clearSignInError: () => void;
  setYoutubeLinkOpen: (open: boolean) => void;
  rememberVideoItems: (items: VideoQueueItem[]) => void;
  getVideoItem: (id: string) => VideoQueueItem | undefined;
  rememberPreviewTracks: (tracks: StreamingTrack[]) => void;
  loadSession: (sourceId?: string) => Promise<void>;
  openSignIn: (sourceId?: string) => Promise<void>;
  cancelSignIn: (sourceId?: string) => Promise<void>;
  acceptSignIn: (session: StreamingSessionSnapshot) => void;
  signOut: (sourceId?: string, stopWork?: boolean) => Promise<void>;
  loadLiked: (more?: boolean) => Promise<void>;
  loadPlaylists: (more?: boolean) => Promise<void>;
  openPlaylist: (remoteId: string, more?: boolean) => Promise<void>;
  search: (query: string, more?: boolean) => Promise<void>;
  globalSearch: GlobalSearch;
  /** Search every enabled source that can search, and show the results. */
  searchEverywhere: (query: string) => Promise<void>;
  /** Load a source's next result page, or retry its failed page. */
  searchMoreIn: (sourceId: string) => Promise<void>;
  playableMatch: PlayableMatchState | null;
  /** Import a refused track from another source: the remembered match, or the one the user picks. */
  findPlayableMatch: (track: StreamingTrack) => Promise<void>;
  confirmPlayableMatch: (candidate: StreamingTrack) => Promise<void>;
  closePlayableMatch: () => void;
  playlistMatch: PlaylistMatchState | null;
  /** Search a playable version for every matchable loaded track of the open Streaming Playlist. */
  findPlaylistMatches: () => Promise<void>;
  setPlaylistMatchChoice: (index: number, choice: string | null) => void;
  setPlaylistMatchAddToPlaylist: (add: boolean) => void;
  confirmPlaylistMatches: () => Promise<void>;
  cancelPlaylistMatchImport: () => Promise<void>;
  closePlaylistMatch: () => void;
  importPlaylist: () => Promise<void>;
  importTracks: (
    ids: string[],
    playlistId?: string | null,
    label?: string | null,
    sourceId?: string,
  ) => Promise<void>;
  resolveConflict: (action: LibraryDecisionAction) => Promise<void>;
  applyImportEvent: (event: StreamingImportEvent) => void;
  applyImportComplete: (event: StreamingImportCompleteEvent) => void;
  cancelImport: () => Promise<void>;
  recoverImportJob: () => Promise<void>;
}
export type CatalogStore = UseBoundStore<StoreApi<CatalogState>>;
export const emptyBrowse = (): SourceBrowseState => ({
  session: null,
  sessionStatus: "idle",
  authStatus: "idle",
  liked: [],
  playlists: [],
  playlistDetail: null,
  playlistDetails: {},
  hideUnavailable: true,
  searchResults: [],
  browserTab: "playlists",
  searchQuery: "",
  searchDraft: "",
  likedStatus: "idle",
  likedLoadingMore: false,
  playlistsStatus: "idle",
  searchStatus: "idle",
  playlistDetailStatus: "idle",
  selectedPlaylistId: null,
  likedCursor: null,
  playlistsCursor: null,
  searchCursor: null,
  selected: new Set(),
  selecting: false,
  signInError: null,
  challenge: null,
  errors: {},
});
export const message = (error: unknown) =>
  error instanceof Error
    ? error.message
    : typeof error === "object" && error !== null && "message" in error
      ? String(error.message)
      : String(error);
export const terminal = (state?: StreamingImportTrackState) =>
  state && ["imported", "skipped", "failed"].includes(state.kind);
/** The source is installed, enabled, loaded, and able to take calls. */
export function sourceReady(
  source: SourceSnapshot | undefined,
): source is SourceSnapshot {
  return (
    !!source?.installed_version &&
    source.enabled &&
    source.loaded &&
    ![
      "not_installed",
      "disabled",
      "update_required",
      "unavailable",
      "cancelling",
    ].includes(source.state)
  );
}
export function sourceAllows(
  source: SourceSnapshot | undefined,
  capability: string,
  session?: StreamingSessionSnapshot | null,
) {
  return (
    sourceReady(source) &&
    !!source.manifest?.capabilities.includes(capability) &&
    (!source.manifest.requires_authentication.includes(
      capability === "track_details"
        ? "tracks.get"
        : capability === "playlist_tracks"
          ? "playlist.tracks"
          : capability === "preview" || capability === "import"
            ? "media.resolve"
            : capability,
    ) ||
      (!!session?.signed_in && !session.expired))
  );
}
/** A track refused with no audio can be matched when another source can search. */
export function canFindPlayableMatch(
  sources: SourceSnapshot[],
  track: StreamingTrack,
) {
  return (
    track.refusal?.reason === "empty_url" &&
    sources.some(
      (source) =>
        source.source_id !== track.source_id &&
        sourceReady(source) &&
        !!source.manifest?.capabilities.includes("search"),
    )
  );
}
/** A matchable track in an open Streaming Playlist: refused with no audio and not in the library. */
export function canMatchInPlaylist(
  sources: SourceSnapshot[],
  track: StreamingTrack,
  states: Record<string, StreamingImportTrackState>,
) {
  return (
    canFindPlayableMatch(sources, track) &&
    !track.library_song_id &&
    states[onlinePreviewQueueId(track.source_id, track.remote_track_id)]
      ?.kind !== "imported"
  );
}
export const trackKey = (track: StreamingTrack) =>
  onlinePreviewQueueId(track.source_id, track.remote_track_id);

export type RegistryActions = Pick<
  CatalogState,
  | "loadSourcesSupport"
  | "applySources"
  | "loadSources"
  | "applySource"
  | "applyRegistries"
  | "applyMarket"
  | "loadRegistries"
  | "receiveRegistryLinks"
  | "clearRegistryLink"
  | "loadMarket"
  | "setYoutubeLinkOpen"
  | "rememberVideoItems"
  | "getVideoItem"
  | "rememberPreviewTracks"
>;
export type BrowseActions = Pick<
  CatalogState,
  | "setActiveView"
  | "setActiveSource"
  | "setBrowserTab"
  | "setHideUnavailable"
  | "setSelection"
  | "setSelecting"
  | "closePlaylist"
  | "setSearchDraft"
  | "clearSearch"
  | "setSignInError"
  | "clearSignInError"
  | "loadSession"
  | "openSignIn"
  | "cancelSignIn"
  | "acceptSignIn"
  | "signOut"
  | "loadLiked"
  | "loadPlaylists"
  | "openPlaylist"
  | "search"
  | "searchEverywhere"
  | "searchMoreIn"
>;
export type ImportActions = Pick<
  CatalogState,
  | "dismissImportRun"
  | "importPlaylist"
  | "importTracks"
  | "resolveConflict"
  | "applyImportEvent"
  | "applyImportComplete"
  | "cancelImport"
  | "recoverImportJob"
>;
export type MatchActions = Pick<
  CatalogState,
  | "findPlayableMatch"
  | "confirmPlayableMatch"
  | "closePlayableMatch"
  | "findPlaylistMatches"
  | "setPlaylistMatchChoice"
  | "setPlaylistMatchAddToPlaylist"
  | "confirmPlaylistMatches"
  | "cancelPlaylistMatchImport"
  | "closePlaylistMatch"
>;

export type CatalogStateUpdate =
  | Partial<CatalogState>
  | ((state: CatalogState) => Partial<CatalogState>);
export interface CatalogStoreHandle {
  getState: () => CatalogState;
  setState: (update: CatalogStateUpdate) => void;
  subscribe: (
    listener: (state: CatalogState, previousState: CatalogState) => void,
  ) => () => void;
}
export interface CatalogBrowseInternals {
  browse: (id: string) => SourceBrowseState;
  patch: (id: string, update: Partial<SourceBrowseState>) => void;
  activePatch: (update: Partial<SourceBrowseState>) => void;
  fail: (id: string, operation: string, error: unknown) => void;
  findTrack: (id: string, remote: string) => StreamingTrack | undefined;
  generation: (id: string, operation: string) => () => boolean;
  invalidate: (id: string) => void;
}
export interface CatalogImportInternals {
  importMatch: (
    original: StreamingTrack,
    sourceId: string,
    remoteTrackId: string,
    label: string,
  ) => Promise<void>;
  importFinished: () => Promise<void>;
  rememberMatch: (candidateKey: string, originalKey: string) => void;
}
export interface CatalogSliceContext {
  backend: Backend;
  store: CatalogStoreHandle;
  browse: CatalogBrowseInternals;
  imports: CatalogImportInternals;
}
