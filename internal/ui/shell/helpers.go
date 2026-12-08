package shell

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
	"golang.org/x/text/unicode/norm"
)

const seekStepMS uint64 = 5000

func tr(store *uistate.AppStore, key string, vars ...map[string]any) string {
	if store != nil && store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.T(key, vars...)
	}
	return key
}

func trOr(store *uistate.AppStore, key, fallback string, vars ...map[string]any) string {
	if value := tr(store, key, vars...); value != key {
		return value
	}
	return fallback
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
	if ms <= 0 {
		return "0:00"
	}
	seconds := ms / 1000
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
	if ak == "" && bk == "" {
		return 0
	}
	if ak == "" {
		return 1
	}
	if bk == "" {
		return -1
	}
	return strings.Compare(ak, bk)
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
		if a.DurationMS != b.DurationMS {
			if a.DurationMS > b.DurationMS {
				c = -1
			} else {
				c = 1
			}
		}
	default: // recent
		if a.ImportedAt != b.ImportedAt {
			if a.ImportedAt > b.ImportedAt {
				c = -1
			} else {
				c = 1
			}
		}
	}
	if c == 0 {
		c = compareText(a.Title, b.Title)
	}
	if c == 0 {
		c = strings.Compare(a.Hash, b.Hash)
	}
	return c
}

func sortedSongs(songs []model.Song, mode config.LibrarySortMode) []model.Song {
	out := append([]model.Song(nil), songs...)
	slices.SortStableFunc(out, func(a, b model.Song) int { return compareSongs(a, b, mode) })
	return out
}

func songMatchesQuery(song model.Song, query string) bool {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return true
	}
	for _, part := range []string{displayTitle(song), displayArtist(song)} {
		if strings.Contains(strings.ToLower(part), query) {
			return true
		}
	}
	if song.Album != nil && strings.Contains(strings.ToLower(*song.Album), query) {
		return true
	}
	if song.FilePath != nil && strings.Contains(strings.ToLower(*song.FilePath), query) {
		return true
	}
	return false
}

func filteredSortedSongs(songs []model.Song, query string, mode config.LibrarySortMode) []model.Song {
	filtered := make([]model.Song, 0, len(songs))
	for _, song := range songs {
		if songMatchesQuery(song, query) {
			filtered = append(filtered, song)
		}
	}
	return sortedSongs(filtered, mode)
}

func sortModeOption(mode config.LibrarySortMode) string {
	switch mode {
	case config.LibrarySortTitleAsc:
		return "Title A–Z"
	case config.LibrarySortArtistAsc:
		return "Artist A–Z"
	default:
		return "Recently imported"
	}
}

func librarySortMode(option string) config.LibrarySortMode {
	switch option {
	case "Title A–Z", "title":
		return config.LibrarySortTitleAsc
	case "Artist A–Z", "artist":
		return config.LibrarySortArtistAsc
	case "duration", "duration_desc":
		return config.LibrarySortMode("duration")
	default:
		return config.LibrarySortRecentlyImported
	}
}

func setSortMode(store *uistate.AppStore, option string) {
	mode := librarySortMode(option)
	store.SortMode.Set(mode)
	if store.Services != nil && store.Services.Config != nil {
		_ = store.Services.Config.Update(func(cfg *config.AppConfig) { cfg.LibrarySortMode = &mode })
	}
}

func youtubeEnabled(store *uistate.AppStore) bool {
	if store == nil || store.Services == nil || store.Services.Config == nil {
		return false
	}
	cfg := store.Services.Config.Config()
	return (&cfg).EffectiveYoutubeSourceEnabled()
}

func selectedSongIDs(store *uistate.AppStore) []string {
	return append([]string(nil), store.SelectedSongIDs.Peek()...)
}

func songIDsInLibraryOrder(store *uistate.AppStore, ids []string) []string {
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

func queueSongs(store *uistate.AppStore, ids []string, next bool) {
	ids = songIDsInLibraryOrder(store, ids)
	if len(ids) == 0 {
		return
	}
	if next {
		store.PlayNextSongs(ids, "")
		return
	}
	store.EnqueueSongs(ids, "")
}

func deleteSongs(store *uistate.AppStore, ids []string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Library == nil {
		return
	}
	label := fmt.Sprintf("Delete %d songs?", len(ids))
	if len(ids) == 1 {
		label = "Delete song?"
	}
	store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogConfirmation, Confirmation: &uistate.ConfirmationDialog{
		Title: label, Message: "This removes the selected music from the library.", ConfirmLabel: "Delete", CancelLabel: "Cancel", Danger: true,
		OnConfirm: func() {
			store.CloseDialog()
			store.Run("Delete songs", func(ctx context.Context) error {
				_, err := store.Services.Library.DeleteSongs(ctx, ids)
				if err != nil {
					return err
				}
				if store.Services.Audio != nil {
					err = store.Services.Audio.InvalidateDeletedSongs(ctx, ids)
				}
				if err == nil && store.Services.CDG != nil {
					err = store.Services.CDG.InvalidateDeletedSongs(ctx, ids)
				}
				if err == nil && store.Services.Lyrics != nil {
					err = store.Services.Lyrics.InvalidateDeletedSongs(ctx, ids)
				}
				store.RefreshLibrary()
				return err
			})
		},
	}})
}

func createPlaylistDialog(store *uistate.AppStore, addSongIDs []string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	store.ShowDialog(uistate.ActiveDialogState{Kind: uistate.DialogInput, Input: &uistate.InputDialog{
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

func ImportPaths(store *uistate.AppStore, paths []string) {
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

func separateSongs(store *uistate.AppStore, ids []string) {
	if len(ids) == 0 || store.Services == nil || store.Services.Separator == nil {
		return
	}
	store.Run("Separate stems", func(ctx context.Context) error {
		return store.Services.Separator.StartBatch(ctx, ids)
	})
}

func toggleMute(store *uistate.AppStore) {
	playback := store.Playback.Peek()
	volume := playback.Volume
	if volume <= 0 {
		volume = 1
	} else {
		volume = 0
	}
	store.SetVolume(volume)
}

func adjustLyricsFont(store *uistate.AppStore, delta float32) {
	size := store.LyricsFontSize.Peek() + delta
	if size < 20 {
		size = 20
	}
	if size > 64 {
		size = 64
	}
	store.LyricsFontSize.Set(size)
}

func pageLyrics(store *uistate.AppStore, delta int) {
	state := store.PlainTextPage.Peek()
	if state.PageCount <= 0 {
		return
	}
	state.PageIndex += delta
	if state.PageIndex < 0 {
		state.PageIndex = 0
	}
	if state.PageIndex >= state.PageCount {
		state.PageIndex = state.PageCount - 1
	}
	store.PlainTextPage.Set(state)
}

func firstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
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
	first, _ := firstRune(s)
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

func uiString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case *string:
		if x == nil {
			return ""
		}
		return *x
	default:
		return fmt.Sprint(x)
	}
}

var searchFocusRequest = ui.NewSignal(0)

func requestSearchFocus() { searchFocusRequest.Set(searchFocusRequest.Peek() + 1) }
