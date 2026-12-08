package shell

import (
	"context"
	"runtime"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

func stopPlayback(store *uistate.AppStore) {
	if store.Services == nil || store.Services.Audio == nil {
		playback := store.Playback.Peek()
		playback.IsPlaying = false
		playback.PositionMS = 0
		store.Playback.Set(playback)
		return
	}
	store.Run("Stop playback", func(ctx context.Context) error {
		_, err := store.Services.Audio.Stop(ctx)
		return err
	})
}

type shellAudioNext interface {
	Next(context.Context) error
}

type shellAudioPrevious interface {
	Prev(context.Context) error
}

func playNextQueuedSong(store *uistate.AppStore) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	audio, ok := store.Services.Audio.(shellAudioNext)
	if !ok {
		return
	}
	store.Run("Next track", audio.Next)
}

func playPreviousSong(store *uistate.AppStore) {
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	audio, ok := store.Services.Audio.(shellAudioPrevious)
	if !ok {
		store.Seek(0)
		return
	}
	store.Run("Previous track", func(ctx context.Context) error {
		if err := audio.Prev(ctx); err != nil {
			if _, seekErr := store.Services.Audio.Seek(ctx, 0); seekErr == nil {
				return nil
			}
			return err
		}
		return nil
	})
}

func adjustPitch(store *uistate.AppStore, delta int8) {
	semitones := store.PitchSemitones.Peek() + delta
	if semitones < -6 {
		semitones = -6
	}
	if semitones > 6 {
		semitones = 6
	}
	store.PitchSemitones.Set(semitones)
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	store.Run("Set pitch", func(ctx context.Context) error {
		_, err := store.Services.Audio.SetPitchSemitones(ctx, semitones)
		return err
	})
}

func adjustTempo(store *uistate.AppStore, delta float32) {
	rate := store.TempoRatio.Peek() + delta
	if rate < 0.5 {
		rate = 0.5
	}
	if rate > 1.5 {
		rate = 1.5
	}
	store.TempoRatio.Set(rate)
	if store.Services == nil || store.Services.Audio == nil {
		return
	}
	store.Run("Set tempo", func(ctx context.Context) error {
		_, err := store.Services.Audio.SetTempoRate(ctx, rate)
		return err
	})
}

func toggleFullscreen(store *uistate.AppStore, win *mygo.Window) {
	open := !store.IsFullscreen.Peek()
	store.IsFullscreen.Set(open)
	if win != nil {
		win.SetFullScreen(open)
	}
}

func seekBy(store *uistate.AppStore, delta int64) {
	playback := store.Playback.Peek()
	if playback.SongID == nil || *playback.SongID == "" {
		return
	}
	position := int64(playback.PositionMS) + delta
	if position < 0 {
		position = 0
	}
	if playback.DurationMS != nil && uint64(position) > *playback.DurationMS {
		position = int64(*playback.DurationMS)
	}
	store.Seek(uint64(position))
}

func handleEscape(store *uistate.AppStore, win *mygo.Window) bool {
	if store.ActiveDialog.Peek().Kind != uistate.DialogNone {
		store.CloseDialog()
		return true
	}
	if store.SettingsOpen.Peek() {
		store.SettingsOpen.Set(false)
		return true
	}
	if store.QueueOpen.Peek() {
		store.QueueOpen.Set(false)
		return true
	}
	if store.IsFullscreen.Peek() {
		store.IsFullscreen.Set(false)
		if win != nil {
			win.SetFullScreen(false)
		}
		return true
	}
	if store.SearchQuery.Peek() != "" {
		store.SearchQuery.Set("")
		return true
	}
	return false
}

func commandPressed(ev ui.KeyEvent) bool {
	// Shift is allowed so Cmd/Ctrl+= and Cmd/Ctrl+Shift+= both increase the lyrics font.
	return ev.Mods&ui.Cmd != 0 && ev.Mods&^(ui.Cmd|ui.Shift) == 0
}

// HandleKeyEvent routes OpenKara's application shortcuts. The optional
// window is used only for fullscreen/window chrome side effects; passing no
// window keeps the router fully testable.
func HandleKeyEvent(store *uistate.AppStore, ev ui.KeyEvent, windows ...*mygo.Window) bool {
	var win *mygo.Window
	if len(windows) > 0 {
		win = windows[0]
	}
	if commandPressed(ev) {
		switch ev.Key {
		case ui.KeyB:
			store.SidebarOpen.Set(!store.SidebarOpen.Peek())
			return true
		case ui.KeyO:
			promptImport(store)
			return true
		case ui.KeyComma:
			store.SettingsOpen.Set(!store.SettingsOpen.Peek())
			return true
		case ui.KeyL:
			if youtubeEnabled(store) {
				openYouTubeLinkDialog(store)
				return true
			}
			return false
		case ui.KeyF:
			store.SidebarOpen.Set(true)
			requestSearchFocus()
			return true
		case ui.KeyPeriod:
			stopPlayback(store)
			return true
		case ui.KeyS:
			if id := store.Playback.Peek().SongID; id != nil && *id != "" {
				separateSongs(store, []string{*id})
			}
			return true
		case ui.KeyLeft:
			seekBy(store, -int64(seekStepMS))
			return true
		case ui.KeyRight:
			seekBy(store, int64(seekStepMS))
			return true
		case ui.KeyEqual:
			adjustLyricsFont(store, 4)
			return true
		case ui.KeyMinus:
			adjustLyricsFont(store, -4)
			return true
		case ui.Key0:
			store.LyricsFontSize.Set(32)
			return true
		}
		return false
	}

	if ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
		return false
	}
	switch ev.Key {
	case ui.KeyPageUp:
		pageLyrics(store, -1)
		return true
	case ui.KeyPageDown:
		pageLyrics(store, 1)
		return true
	case ui.KeyQ:
		store.QueueOpen.Set(!store.QueueOpen.Peek())
		return true
	case ui.KeyM:
		toggleMute(store)
		return true
	case ui.KeyF:
		toggleFullscreen(store, win)
		return true
	case ui.KeySpace:
		store.TogglePlayback()
		return true
	case ui.KeyUp:
		volume := store.Playback.Peek().Volume + 0.05
		if volume > 1 {
			volume = 1
		}
		store.SetVolume(volume)
		return true
	case ui.KeyDown:
		volume := store.Playback.Peek().Volume - 0.05
		if volume < 0 {
			volume = 0
		}
		store.SetVolume(volume)
		return true
	case ui.KeyEscape:
		return handleEscape(store, win)
	}
	return false
}

// BindShortcuts installs OpenKara's keyboard shortcuts in the current native
// UI component. WindowChrome calls it; it is exported for tests and for an
// app shell that renders chrome through another composition root.
func BindShortcuts(store *uistate.AppStore, win *mygo.Window) {
	bind := func(mods ui.Modifiers, key ui.Key) {
		ui.Shortcut(mods, key, func() { HandleKeyEvent(store, ui.KeyEvent{Key: key, Mods: mods}, win) })
	}
	for _, key := range []ui.Key{ui.KeyB, ui.KeyO, ui.KeyComma, ui.KeyF, ui.KeyPeriod, ui.KeyS, ui.KeyLeft, ui.KeyRight, ui.KeyEqual, ui.KeyMinus, ui.Key0} {
		bind(ui.Cmd, key)
	}
	if youtubeEnabled(store) {
		bind(ui.Cmd, ui.KeyL)
	}
	for _, key := range []ui.Key{ui.KeyPageUp, ui.KeyPageDown, ui.KeyQ, ui.KeyM, ui.KeyF, ui.KeySpace, ui.KeyUp, ui.KeyDown, ui.KeyEscape} {
		bind(0, key)
	}
}

// BuildAppMenu builds the native application menu. On macOS the caller
// installs it with mygo.App.SetMenu; Window.SetMenu is a no-op there.
func BuildAppMenu(store *uistate.AppStore, win *mygo.Window) *mygo.Menu {
	click := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { fn() }
	}
	_ = win
	importItem := &mygo.MenuItem{Label: tr(store, "windowChrome.import"), Accelerator: "CmdOrCtrl+O", Click: click(func() { promptImport(store) })}
	closeItem := func() *mygo.MenuItem { return &mygo.MenuItem{Role: mygo.RoleClose} }
	editMenu := &mygo.MenuItem{Label: tr(store, "windowChrome.edit"), Submenu: []*mygo.MenuItem{
		{Role: mygo.RoleUndo},
		{Role: mygo.RoleRedo},
		mygo.Separator(),
		{Role: mygo.RoleCut},
		{Role: mygo.RoleCopy},
		{Role: mygo.RolePaste},
		{Role: mygo.RoleSelectAll},
	}}
	windowMenu := &mygo.MenuItem{Label: tr(store, "windowChrome.window"), Submenu: []*mygo.MenuItem{
		{Role: mygo.RoleMinimize},
		{Role: mygo.RoleZoom},
		mygo.Separator(),
		closeItem(),
	}}
	helpMenu := &mygo.MenuItem{Label: tr(store, "windowChrome.help"), Submenu: []*mygo.MenuItem{
		{Label: tr(store, "windowChrome.copyDebugInfo"), Click: click(func() { copyDebugInfo(store) })},
		mygo.Separator(),
	}}

	items := []*mygo.MenuItem{}
	if runtime.GOOS == "darwin" {
		items = append(items, &mygo.MenuItem{Label: tr(store, "app.name"), Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			mygo.Separator(),
			{Label: tr(store, "windowChrome.settings"), Accelerator: "CmdOrCtrl+,", Click: click(func() { store.SettingsOpen.Set(!store.SettingsOpen.Peek()) })},
			{Label: tr(store, "windowChrome.switchLibrary"), Click: click(func() { store.SettingsOpen.Set(!store.SettingsOpen.Peek()) })},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}})
	}
	fileItems := []*mygo.MenuItem{importItem, mygo.Separator()}
	if runtime.GOOS != "darwin" {
		fileItems = append(fileItems,
			&mygo.MenuItem{Label: tr(store, "windowChrome.switchLibrary"), Click: click(func() { store.SettingsOpen.Set(!store.SettingsOpen.Peek()) })},
			mygo.Separator(),
		)
	}
	fileItems = append(fileItems, closeItem())
	if runtime.GOOS != "darwin" {
		fileItems = append(fileItems, &mygo.MenuItem{Role: mygo.RoleQuit})
	}
	items = append(items, &mygo.MenuItem{Label: tr(store, "windowChrome.file"), Submenu: fileItems}, editMenu)
	if runtime.GOOS == "darwin" {
		items = append(items, &mygo.MenuItem{Label: tr(store, "windowChrome.view"), Submenu: []*mygo.MenuItem{
			{Label: trOr(store, "windowChrome.toggleSidebar", "Toggle Sidebar"), Accelerator: "CmdOrCtrl+B", Click: click(func() { store.SidebarOpen.Set(!store.SidebarOpen.Peek()) })},
			mygo.Separator(),
			{Role: mygo.RoleToggleFullScreen},
		}})
	}
	items = append(items, windowMenu, helpMenu)
	return mygo.NewMenu(items)
}

func copyDebugInfo(store *uistate.AppStore) {
	text := "OpenKara debug info"
	write := func(extra string) {
		if extra != "" {
			text += "\n" + extra
		}
		go mygo.Clipboard.WriteText(text)
	}
	if store == nil || store.Services == nil || store.Services.Library == nil {
		write("")
		return
	}
	store.RunValue("Copy debug info", func(ctx context.Context) (any, error) {
		logs, err := store.Services.Library.CopyDebugLogs(ctx)
		if err != nil {
			return "", nil
		}
		return "Debug logs: " + logs, nil
	}, func(value any) {
		extra, _ := value.(string)
		write(extra)
	})
}

// BindFileDrop imports files and folders dropped anywhere on the window. The
// returned function unbinds the handler.
func BindFileDrop(win *mygo.Window, store *uistate.AppStore) func() {
	if win == nil {
		return func() {}
	}
	return win.OnFileDrop(func(e *mygo.FileDropEvent) {
		ImportPaths(store, append([]string(nil), e.Paths...))
	})
}
