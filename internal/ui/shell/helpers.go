package shell

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"golang.org/x/text/unicode/norm"
)

const seekStepMS uint64 = 5000

func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.T(key, vars...)
	}
	return key
}

func trOr(store *appstate.Store, key, fallback string, vars ...map[string]any) string {
	if value := tr(store, key, vars...); value != key {
		return value
	}
	return fallback
}

// txt renders text with a size and color plus extra attributes.
func txt[V ui.StringValue](v V, size float32, color style.Color, attrs ...style.Attr) ui.Element {
	return ui.Text(v).Style(append([]style.Attr{style.FontSize(size), style.TextColor(color)}, attrs...)...)
}

// stat renders small dimmed tabular-numeral text (durations, counts, percents).
func stat[V ui.StringValue](theme uikit.Theme, v V, attrs ...style.Attr) ui.Element {
	return txt(v, 11, theme.TextDim, append([]style.Attr{style.FontFeatures("tnum")}, attrs...)...)
}

// dot renders a small round color indicator.
func dot(size float32, color style.Color, attrs ...style.Attr) ui.Element {
	return ui.Box().Style(append([]style.Attr{style.Width(size), style.Height(size), style.Radius(9999), style.Background(color), style.NoShrink(true)}, attrs...)...)
}

func displayTitle(song model.Song) string {
	if song.Title != nil && strings.TrimSpace(*song.Title) != "" {
		return strings.TrimSpace(*song.Title)
	}
	if song.FilePath != nil && *song.FilePath != "" {
		return *song.FilePath
	}
	return "Untitled"
}

func displayArtist(song model.Song) string {
	if song.Artist != nil && strings.TrimSpace(*song.Artist) != "" {
		return strings.TrimSpace(*song.Artist)
	}
	return "Unknown artist"
}

func formatDuration(ms int64) string {
	seconds := max(ms, 0) / 1000
	minutes := seconds / 60
	seconds %= 60
	if minutes >= 60 {
		return fmt.Sprintf("%d:%02d:%02d", minutes/60, minutes%60, seconds)
	}
	return fmt.Sprintf("%d:%02d", minutes, seconds)
}

func normalizeText(s *string) string {
	if s == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(*s))
}

func compareText(a, b *string) int {
	ak, bk := normalizeText(a), normalizeText(b)
	if ak == "" || bk == "" {
		// empty values sort last
		return cmp.Compare(boolScore(ak == ""), boolScore(bk == ""))
	}
	return strings.Compare(ak, bk)
}

func boolScore(v bool) int {
	if v {
		return 1
	}
	return 0
}

func compareSongs(a, b model.Song, mode config.LibrarySortMode) int {
	var c int
	switch mode {
	case config.LibrarySortTitleAsc, "title":
		c = compareText(a.Title, b.Title)
		if c == 0 {
			c = compareText(a.Artist, b.Artist)
		}
	case config.LibrarySortArtistAsc, "artist":
		c = compareText(a.Artist, b.Artist)
		if c == 0 {
			c = compareText(a.Title, b.Title)
		}
	case "duration", "duration_desc":
		c = cmp.Compare(b.DurationMS, a.DurationMS)
	default: // recent
		c = cmp.Compare(b.ImportedAt, a.ImportedAt)
	}
	if c == 0 {
		c = compareText(a.Title, b.Title)
	}
	if c == 0 {
		c = strings.Compare(a.Hash, b.Hash)
	}
	return c
}

func songMatchesQuery(song model.Song, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	if strings.Contains(strings.ToLower(displayTitle(song)), query) || strings.Contains(strings.ToLower(displayArtist(song)), query) {
		return true
	}
	for _, field := range []*string{song.Album, song.FilePath} {
		if field != nil && strings.Contains(strings.ToLower(*field), query) {
			return true
		}
	}
	return false
}

func filterSongs(songs []model.Song, keep func(model.Song) bool) []model.Song {
	filtered := make([]model.Song, 0, len(songs))
	for _, song := range songs {
		if keep(song) {
			filtered = append(filtered, song)
		}
	}
	return filtered
}

func filteredSortedSongs(songs []model.Song, query string, mode config.LibrarySortMode) []model.Song {
	out := filterSongs(songs, func(song model.Song) bool { return songMatchesQuery(song, query) })
	slices.SortStableFunc(out, func(a, b model.Song) int { return compareSongs(a, b, mode) })
	return out
}

func sortModeOption(store *appstate.Store, mode config.LibrarySortMode) string {
	switch mode {
	case config.LibrarySortTitleAsc:
		return tr(store, "sidebar.sortMode.title_asc")
	case config.LibrarySortArtistAsc:
		return tr(store, "sidebar.sortMode.artist_asc")
	default:
		return tr(store, "sidebar.sortMode.recently_imported")
	}
}

func librarySortMode(store *appstate.Store, option string) config.LibrarySortMode {
	switch option {
	case tr(store, "sidebar.sortMode.title_asc"):
		return config.LibrarySortTitleAsc
	case tr(store, "sidebar.sortMode.artist_asc"):
		return config.LibrarySortArtistAsc
	default:
		return config.LibrarySortRecentlyImported
	}
}

func setSortMode(store *appstate.Store, option string) {
	mode := librarySortMode(store, option)
	store.SortMode.Set(mode)
	if store.Services != nil && store.Services.Config != nil {
		_ = store.Services.Config.Update(func(cfg *config.AppConfig) { cfg.LibrarySortMode = &mode })
	}
}

func youtubeEnabled(store *appstate.Store) bool {
	if store == nil || store.Services == nil || store.Services.Config == nil {
		return false
	}
	cfg := store.Services.Config.Config()
	return (&cfg).EffectiveYoutubeSourceEnabled()
}

func songIDsInLibraryOrder(store *appstate.Store, ids []string) []string {
	if len(ids) <= 1 {
		return append([]string(nil), ids...)
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	ordered := make([]string, 0, len(ids))
	for _, song := range store.Songs.Peek() {
		if wanted[song.Hash] {
			ordered = append(ordered, song.Hash)
			delete(wanted, song.Hash)
		}
	}
	for _, id := range ids {
		if wanted[id] {
			ordered = append(ordered, id)
		}
	}
	return ordered
}

func queueSongs(store *appstate.Store, ids []string, next bool) {
	ids = songIDsInLibraryOrder(store, ids)
	if len(ids) == 0 {
		return
	}
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	verb := "Enqueue songs"
	call := store.Services.Audio.Enqueue
	if next {
		verb = "Play songs next"
		call = store.Services.Audio.PlayNext
	}
	store.RunValue(verb, func(ctx context.Context) (any, error) { return call(ctx, ids, "") }, func(value any) {
		if items, ok := value.([]model.QueueItem); ok {
			store.Queue.Set(items)
		}
	})
}

// playbackSnapshot applies a snapshot returned by the audio engine for verbs
// that do not emit a state hook of their own.
func playbackSnapshot(store *appstate.Store, action string, call func(context.Context) (model.PlaybackSnapshot, error)) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	store.RunValue(action, func(ctx context.Context) (any, error) { return call(ctx) }, func(value any) {
		if snapshot, ok := value.(model.PlaybackSnapshot); ok {
			store.Playback.Set(snapshot)
		}
	})
}

func seekAudio(store *appstate.Store, positionMS uint64) {
	engine := store.Services.Audio
	playbackSnapshot(store, "Seek", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Seek(ctx, positionMS) })
}

func volumeAudio(store *appstate.Store, volume float32) {
	engine := store.Services.Audio
	playbackSnapshot(store, "Set volume", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.SetVolume(ctx, volume) })
}

func toggleAudio(store *appstate.Store) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	if store.Playback.Peek().IsPlaying {
		playbackSnapshot(store, "Pause", engine.Pause)
	} else {
		playbackSnapshot(store, "Play", engine.Play)
	}
}

func playSong(store *appstate.Store, songID string) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	engine := store.Services.Audio
	playbackSnapshot(store, "Play song", func(ctx context.Context) (model.PlaybackSnapshot, error) { return engine.Load(ctx, songID, 0, true) })
}

type deletionInvalidator interface {
	InvalidateDeletedSongs(context.Context, []string) error
}

func deleteSongs(store *appstate.Store, ids []string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	label := fmt.Sprintf("Delete %d songs?", len(ids))
	if len(ids) == 1 {
		label = "Delete song?"
	}
	store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogConfirmation, Confirmation: &appstate.ConfirmationDialog{
		Title: label, Message: "This removes the selected music from the library.", ConfirmLabel: "Delete", CancelLabel: "Cancel", Danger: true,
		OnConfirm: func() {
			store.CloseDialog()
			store.Run("Delete songs", func(ctx context.Context) error {
				if _, err := store.Services.Library.DeleteSongs(ctx, ids); err != nil {
					return err
				}
				var err error
				for _, svc := range []deletionInvalidator{store.Services.Audio, store.Services.CDG, store.Services.Lyrics} {
					if svc != nil && err == nil {
						err = svc.InvalidateDeletedSongs(ctx, ids)
					}
				}
				store.RefreshLibrary()
				return err
			})
		},
	}})
}

func createPlaylistDialog(store *appstate.Store, addSongIDs []string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.ShowDialog(appstate.ActiveDialogState{Kind: appstate.DialogInput, Input: &appstate.InputDialog{
		Title: "Create Playlist", Placeholder: "Playlist name", SubmitLabel: "Create",
		OnSubmit: func(name string) {
			name = strings.TrimSpace(name)
			if name == "" {
				return
			}
			store.CloseDialog()
			store.Run("Create playlist", func(ctx context.Context) error {
				playlist, err := store.Services.Library.CreatePlaylist(ctx, name)
				if err == nil && len(addSongIDs) > 0 {
					err = store.Services.Library.AddSongsToPlaylist(ctx, playlist.ID, addSongIDs)
				}
				if err == nil {
					store.RefreshLibrary()
				}
				return err
			})
		},
	}})
}

func ImportPaths(store *appstate.Store, paths []string) {
	if len(paths) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	store.Run("Import songs", func(ctx context.Context) error {
		library := store.Services.Library
		expanded, err := library.ExpandImportPaths(ctx, paths)
		if err != nil {
			return err
		}
		if len(expanded.Paths) == 0 {
			return nil
		}
		result, err := library.ImportSongs(ctx, expanded.Paths, model.ImportSongsOptions{})
		if err == nil && len(result.Imported) > 0 {
			store.RefreshLibrary()
		}
		return err
	})
}

func separateSongs(store *appstate.Store, ids []string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Separate stems", func(ctx context.Context) error {
		return store.Services.Separator.StartBatch(ctx, ids)
	})
}

func toggleMute(store *appstate.Store) {
	volume := store.Playback.Peek().Volume
	if volume <= 0 {
		volume = 1
	} else {
		volume = 0
	}
	volumeAudio(store, volume)
}

func adjustLyricsFont(store *appstate.Store, delta float32) {
	store.LyricsFontSize.Set(max(20, min(64, store.LyricsFontSize.Peek()+delta)))
}

func pageLyrics(store *appstate.Store, delta int) {
	state := store.PlainTextPage.Peek()
	if state.PageCount <= 0 {
		return
	}
	state.PageIndex = max(0, min(state.PageIndex+delta, state.PageCount-1))
	store.PlainTextPage.Set(state)
}

func primaryShortcutDisplay(key string) string {
	if runtime.GOOS == "darwin" {
		return "⌘" + key
	}
	return "Ctrl+" + key
}

func revealFolderPath(path string) error {
	if path == "" {
		return os.ErrNotExist
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func attachContextMenu(el ui.Element, build func(*ui.Menu)) ui.Element {
	if runtime.GOOS == "darwin" {
		// shortcut: beta.6's system popup path is unreliable on macOS in the
		// live app; use the in-window menu there until MyGo's popup is fixed.
		return el.PopoverMenu(build)
	}
	return el.ContextMenu(build)
}

func alphabetBucket(s string) string {
	s = strings.TrimSpace(norm.NFC.String(s))
	if s == "" {
		return "#"
	}
	first, _ := utf8.DecodeRuneInString(s)
	if first >= 0x4e00 && first <= 0x9fff {
		return "#"
	}
	for _, r := range norm.NFD.String(string(first)) {
		if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Me, r) {
			continue
		}
		if r >= 'a' && r <= 'z' {
			return string(r - 'a' + 'A')
		}
		if r >= 'A' && r <= 'Z' {
			return string(r)
		}
		break
	}
	return "#"
}

func alphabetIndex(songs []model.Song, mode config.LibrarySortMode) map[string]int {
	out := map[string]int{}
	for i, song := range songs {
		key := displayTitle(song)
		if mode == config.LibrarySortArtistAsc {
			key = displayArtist(song)
		}
		bucket := alphabetBucket(key)
		if _, ok := out[bucket]; !ok {
			out[bucket] = i
		}
	}
	return out
}

var searchFocusRequest = ui.NewSignal(0)

func requestSearchFocus() { searchFocusRequest.Set(searchFocusRequest.Peek() + 1) }

// selectedAttr is the shared selected/hoverable row look of the sidebar.
func selectedAttr(theme uikit.Theme) style.Attr {
	return style.Of(style.Background(theme.SelectedBg), style.BorderColor(theme.SelectedBorder), style.Shadow(style.BoxShadow{Spread: 1, Color: theme.SelectedBorder}))
}

func selectableAttr(theme uikit.Theme, active func() bool) style.Attr {
	return style.Dynamic(func() style.Attr {
		if active() {
			return selectedAttr(theme)
		}
		return style.Of(style.Background(style.Transparent), style.BorderColor(style.Transparent), style.Hover(style.Background(rowOverlay(theme))))
	})
}
