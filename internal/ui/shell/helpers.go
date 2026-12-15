package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

const seekStepMS uint64 = 5000

func tr(store *appstate.Store, key string, vars ...map[string]any) string {
	return store.T(key, vars...)
}

func trCount(store *appstate.Store, key string, count int, vars ...map[string]any) string {
	if store.Services != nil && store.Services.I18n != nil {
		return store.Services.I18n.TCount(key, count, vars...)
	}
	return key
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

func formatDuration(ms int64) string {
	seconds := max(ms, 0) / 1000
	minutes := seconds / 60
	seconds %= 60
	if minutes >= 60 {
		return fmt.Sprintf("%d:%02d:%02d", minutes/60, minutes%60, seconds)
	}
	return fmt.Sprintf("%d:%02d", minutes, seconds)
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

func seekAudio(store *appstate.Store, positionMS uint64) { store.Seek(positionMS) }
func volumeAudio(store *appstate.Store, volume float32)  { store.SetVolume(volume) }
func toggleAudio(store *appstate.Store)                  { store.TogglePlayback() }
func playSong(store *appstate.Store, songID string)      { store.PlaySong(songID) }
func playNow(store *appstate.Store, songID string)       { store.PlayNow(songID) }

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
	askConfirm(label, "This removes the selected music from the library.", "Delete", true, func() {
		store.Run("Delete songs", func(ctx context.Context) error {
			res, err := store.Services.Library.DeleteSongs(ctx, ids)
			if err != nil {
				return err
			}
			deleted := res.DeletedSongIDs
			for _, svc := range []deletionInvalidator{store.Services.Audio, store.Services.CDG, store.Services.Lyrics} {
				if svc != nil && err == nil {
					err = svc.InvalidateDeletedSongs(ctx, deleted)
				}
			}
			store.RefreshLibrary()
			if err != nil {
				return err
			}
			if len(res.Failed) != 0 {
				if failure := res.Failed[0].Error; failure != nil && failure.Message != "" {
					return errors.New(failure.Message)
				}
				return fmt.Errorf("failed to delete %d songs", len(res.Failed))
			}
			return nil
		})
	})
}

func createPlaylistDialog(store *appstate.Store, addSongIDs []string) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	askInput(tr(store, "playlist.create"), tr(store, "playlist.name"), tr(store, "common.save"), func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		store.Run("Create playlist", func(ctx context.Context) error {
			playlist, err := store.Services.Library.CreatePlaylist(ctx, name)
			if err == nil && len(addSongIDs) > 0 {
				err = store.Services.Library.AddSongsToPlaylist(ctx, playlist.ID, addSongIDs)
			}
			if err == nil {
				if len(addSongIDs) > 0 {
					store.Notify(appstate.ToastSuccess, tr(store, "playlist.createdAndAddedToast", map[string]any{"count": len(addSongIDs)}), "")
				}
				store.RefreshLibrary()
			}
			return err
		})
	})
}

func renamePlaylistDialog(store *appstate.Store, playlist model.Playlist) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	askInputInitial(tr(store, "playlist.rename"), tr(store, "playlist.name"), tr(store, "common.save"), playlist.Name, func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || name == playlist.Name {
			return
		}
		store.Run(tr(store, "playlist.rename"), func(ctx context.Context) error {
			if err := store.Services.Library.RenamePlaylist(ctx, playlist.ID, name); err == nil {
				store.Post(store.RefreshLibrary)
			} else {
				return err
			}
			return nil
		})
	})
}

func confirmDeletePlaylist(store *appstate.Store, playlist model.Playlist) {
	if store.Services == nil || store.Services.Library == nil {
		return
	}
	title := func() string {
		store.Locale.Get()
		return tr(store, "playlist.delete") + ": " + playlist.Name
	}()
	askConfirm(title, tr(store, "playlist.deleteMessage"), tr(store, "playlist.delete"), true, func() {
		store.Run(tr(store, "playlist.delete"), func(ctx context.Context) error {
			if err := store.Services.Library.DeletePlaylist(ctx, playlist.ID); err != nil {
				return err
			}
			store.Post(func() {
				if store.ActivePlaylistID.Peek() == playlist.ID {
					store.ActivePlaylistID.Set("")
				}
				store.RefreshLibrary()
			})
			return nil
		})
	})
}

type ambiguousCdgChoice struct {
	CdgPath         string
	AudioCandidates []string
	Stem            string
}

func pathStem(path string) string {
	base := filepath.Base(path)
	ext := filepath.Ext(base)
	if ext == "" || len(ext) == len(base) {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(base, ext))
}

func pathExt(path string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
}

func buildAmbiguousCdgChoiceRequests(paths []string) []ambiguousCdgChoice {
	audioByStem := map[string][]string{}
	cdgByStem := map[string][]string{}
	for _, path := range paths {
		stem := pathStem(path)
		if stem == "" {
			continue
		}
		switch pathExt(path) {
		case "cdg":
			cdgByStem[stem] = append(cdgByStem[stem], path)
		case "lrc", "ttml", "lys", "zip":
		default:
			audioByStem[stem] = append(audioByStem[stem], path)
		}
	}
	requests := []ambiguousCdgChoice{}
	for stem, cdgPaths := range cdgByStem {
		candidates := append([]string(nil), audioByStem[stem]...)
		if len(candidates) < 2 {
			continue
		}
		slices.Sort(candidates)
		for _, cdgPath := range cdgPaths {
			requests = append(requests, ambiguousCdgChoice{CdgPath: cdgPath, AudioCandidates: candidates, Stem: stem})
		}
	}
	for stem, candidates := range audioByStem {
		if len(candidates) < 2 {
			continue
		}
		dirs := map[string]bool{}
		for _, candidate := range candidates {
			dirs[filepath.Dir(candidate)] = true
		}
		if len(dirs) != 1 {
			continue
		}
		cdgPath := strings.TrimSuffix(candidates[0], filepath.Ext(candidates[0])) + ".cdg"
		exists := false
		for _, request := range requests {
			if request.CdgPath == cdgPath {
				exists = true
				break
			}
		}
		if !exists {
			sorted := append([]string(nil), candidates...)
			slices.Sort(sorted)
			requests = append(requests, ambiguousCdgChoice{CdgPath: cdgPath, AudioCandidates: sorted, Stem: stem})
		}
	}
	slices.SortFunc(requests, func(a, b ambiguousCdgChoice) int { return strings.Compare(a.CdgPath, b.CdgPath) })
	return requests
}

func applyCdgImportChoice(paths []string, request ambiguousCdgChoice, selected string) ([]string, map[string]string) {
	if selected == "" {
		return paths, map[string]string{}
	}
	filtered := paths[:0]
	for _, path := range paths {
		excluded := false
		for _, candidate := range request.AudioCandidates {
			if path == candidate && candidate != selected {
				excluded = true
				break
			}
		}
		if !excluded {
			filtered = append(filtered, path)
		}
	}
	return filtered, map[string]string{selected: request.CdgPath}
}

func explicitLyricsImportPaths(paths []string) []string {
	out := []string{}
	for _, path := range paths {
		switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
		case "lrc", "ttml", "lys":
			out = append(out, path)
		}
	}
	return out
}

func lyricsMatchDisplay(match model.LyricsMatch) string {
	title, artist := "", ""
	if match.SongTitle != nil {
		title = strings.TrimSpace(*match.SongTitle)
	}
	if match.SongArtist != nil {
		artist = strings.TrimSpace(*match.SongArtist)
	}
	if title != "" && artist != "" {
		return title + " — " + artist
	}
	if title != "" {
		return title
	}
	if artist != "" {
		return artist
	}
	if len(match.SongID) > 8 {
		return match.SongID[:8]
	}
	return match.SongID
}

func notifyLyricsImportResult(store *appstate.Store, result model.ImportLyricsResult) {
	for _, match := range result.Matched {
		store.Notify(appstate.ToastSuccess,
			tr(store, "lyrics.matchedToast", map[string]any{"song": lyricsMatchDisplay(match)}),
			filepath.Base(match.LRCPath))
	}
	for _, path := range result.Unmatched {
		store.Notify(appstate.ToastError,
			tr(store, "lyrics.unmatchedToast", map[string]any{"file": path}),
			"")
	}
}

func promptImportCdgChoice(store *appstate.Store, choice ambiguousCdgChoice) string {
	resolve := make(chan string, 1)
	request := &importCdgChoiceRequest{CdgPath: choice.CdgPath, AudioCandidates: append([]string(nil), choice.AudioCandidates...), Stem: choice.Stem, resolve: resolve}
	store.Post(func() { importCdgChoiceDialog.Set(request) })
	return <-resolve
}

func countImportableSongs(paths []string) int {
	count := 0
	for _, path := range paths {
		switch pathExt(path) {
		case "", "cdg", "lrc", "ttml", "lys":
		default:
			count++
		}
	}
	return count
}

func confirmExpandedImport(store *appstate.Store, expanded model.ExpandedImportPaths) {
	count := countImportableSongs(expanded.Paths)
	if count <= 0 {
		return
	}
	askConfirm(
		tr(store, "library.importPrompt.confirmTitle"),
		tr(store, "library.importPrompt.confirmMessage", map[string]any{"songCount": count}),
		tr(store, "library.importPrompt.confirmOk"),
		false,
		func() { ImportPaths(store, append([]string(nil), expanded.Paths...)) },
	)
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
		lyricsPaths := explicitLyricsImportPaths(expanded.Paths)
		imported, matchedLyrics := 0, 0
		pathsToImport := append([]string(nil), expanded.Paths...)
		explicitCdg := map[string]string{}
		for _, choice := range buildAmbiguousCdgChoiceRequests(pathsToImport) {
			selected := promptImportCdgChoice(store, choice)
			var one map[string]string
			pathsToImport, one = applyCdgImportChoice(pathsToImport, choice, selected)
			for audioPath, cdgPath := range one {
				explicitCdg[audioPath] = cdgPath
			}
		}
		if len(pathsToImport) > 0 {
			result, err := library.ImportSongs(ctx, pathsToImport, model.ImportSongsOptions{ExplicitCdgByAudioPath: explicitCdg})
			if err != nil {
				return err
			}
			imported = len(result.Imported)
			for _, failure := range result.Failed {
				message := failure.Path
				if failure.Error != nil {
					message = failure.Error.Message
				}
				store.Notify(appstate.ToastError, "Import songs", message)
			}
		}
		if len(lyricsPaths) > 0 {
			lyricsResult, err := library.ImportLyricsFiles(ctx, lyricsPaths)
			if err != nil {
				return err
			}
			matchedLyrics = len(lyricsResult.Matched)
			store.Post(func() { notifyLyricsImportResult(store, lyricsResult) })
		}
		if imported > 0 || matchedLyrics > 0 {
			store.Post(store.RefreshLibrary)
		}
		return nil
	})
}

func separateSongs(store *appstate.Store, ids []string) { store.SeparateSongs(ids) }

func toggleMute(store *appstate.Store) { store.ToggleMute() }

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
	build = uikit.StyledMenu(build)
	if runtime.GOOS == "darwin" {
		// shortcut: beta.6's system popup path is unreliable on macOS in the
		// live app; use the in-window menu there until MyGo's popup is fixed.
		return el.PopoverMenu(build)
	}
	return el.ContextMenu(build)
}

var searchFocusRequest = ui.NewSignal(0)

func requestSearchFocus() { searchFocusRequest.Set(searchFocusRequest.Peek() + 1) }

// selectedAttr is the shared selected/hoverable row look of the sidebar.
func selectedAttr(theme uikit.Theme) style.Attr {
	return style.Of(style.Background(theme.SelectedBg), style.BorderColor(style.Transparent))
}

func selectableAttr(theme uikit.Theme, active func() bool) style.Attr {
	return style.Dynamic(func() style.Attr {
		if active() {
			if uikit.Tactile.Get() {
				return style.Of(selectedAttr(theme), uikit.Selected)
			}
			return selectedAttr(theme)
		}
		return style.Of(style.Background(style.Transparent), style.Hover(style.Background(rowOverlay())))
	})
}
