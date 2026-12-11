package shell

import (
	"context"
	"runtime"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func stopPlayback(store *appstate.Store) {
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

func toggleFullscreen(store *appstate.Store, win *mygo.Window) {
	open := !store.IsFullscreen.Peek()
	store.IsFullscreen.Set(open)
	if win != nil {
		win.SetFullScreen(open)
	}
}

func seekBy(store *appstate.Store, delta int64) {
	playback := store.Playback.Peek()
	if playback.SongID == nil || *playback.SongID == "" {
		return
	}
	position := max(int64(0), int64(playback.PositionMS)+delta)
	if playback.DurationMS != nil && uint64(position) > *playback.DurationMS {
		position = int64(*playback.DurationMS)
	}
	seekAudio(store, uint64(position))
}

func adjustVolume(store *appstate.Store, delta float32) {
	volumeAudio(store, max(float32(0), min(float32(1), store.Playback.Peek().Volume+delta)))
}

func handleEscape(store *appstate.Store, win *mygo.Window) bool {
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
	if ev.Mods&ui.Cmd == 0 || ev.Mods&^(ui.Cmd|ui.Shift) != 0 {
		return false
	}
	// Shift is meaningful only where the reference shortcuts allow it:
	// Cmd/Ctrl+Shift+= is the + key, and Cmd/Ctrl+Shift+S is the shifted S.
	return ev.Mods&ui.Shift == 0 || ev.Key == ui.KeyEqual || ev.Key == ui.KeyS
}

// HandleKeyEvent routes OpenKara's application shortcuts. The optional
// window is used only for fullscreen/window chrome side effects; passing no
// window keeps the router fully testable.
func HandleKeyEvent(store *appstate.Store, ev ui.KeyEvent, windows ...*mygo.Window) bool {
	var win *mygo.Window
	if len(windows) > 0 {
		win = windows[0]
	}
	if commandPressed(ev) {
		handled := true
		switch ev.Key {
		case ui.KeyB:
			store.SidebarOpen.Set(!store.SidebarOpen.Peek())
		case ui.KeyO:
			promptImport(store)
		case ui.KeyComma:
			store.SettingsOpen.Set(!store.SettingsOpen.Peek())
		case ui.KeyL:
			if youtubeEnabled(store) {
				openYouTubeLinkDialog(store)
			} else {
				handled = false
			}
		case ui.KeyF:
			store.SidebarOpen.Set(true)
			requestSearchFocus()
		case ui.KeyPeriod:
			stopPlayback(store)
		case ui.KeyS:
			if id := store.Playback.Peek().SongID; id != nil && *id != "" {
				separateSongs(store, []string{*id})
			}
		case ui.KeyLeft:
			seekBy(store, -int64(seekStepMS))
		case ui.KeyRight:
			seekBy(store, int64(seekStepMS))
		case ui.KeyEqual:
			adjustLyricsFont(store, 4)
		case ui.KeyMinus:
			adjustLyricsFont(store, -4)
		case ui.Key0:
			store.LyricsFontSize.Set(32)
		default:
			handled = false
		}
		return handled
	}

	if ev.Mods&(ui.Ctrl|ui.Alt|ui.Super) != 0 {
		return false
	}
	handled := true
	switch ev.Key {
	case ui.KeyPageUp:
		pageLyrics(store, -1)
	case ui.KeyPageDown:
		pageLyrics(store, 1)
	case ui.KeyQ:
		store.QueueOpen.Set(!store.QueueOpen.Peek())
	case ui.KeyM:
		toggleMute(store)
	case ui.KeyF:
		toggleFullscreen(store, win)
	case ui.KeySpace:
		toggleAudio(store)
	case ui.KeyUp:
		adjustVolume(store, 0.05)
	case ui.KeyDown:
		adjustVolume(store, -0.05)
	case ui.KeyEscape:
		handled = handleEscape(store, win)
	default:
		handled = false
	}
	return handled
}

// BindShortcuts installs OpenKara's keyboard shortcuts in the current native
// UI component. WindowChrome calls it; it is exported for tests and for an
// app shell that renders chrome through another composition root.
func BindShortcuts(store *appstate.Store, win *mygo.Window) {
	bind := func(mods ui.Modifiers, key ui.Key) {
		ui.Shortcut(mods, key, func() { HandleKeyEvent(store, ui.KeyEvent{Key: key, Mods: mods}, win) })
	}
	for _, key := range []ui.Key{ui.KeyB, ui.KeyO, ui.KeyComma, ui.KeyF, ui.KeyPeriod, ui.KeyS, ui.KeyLeft, ui.KeyRight, ui.KeyEqual, ui.KeyMinus, ui.Key0} {
		bind(ui.Cmd, key)
	}
	for _, key := range []ui.Key{ui.KeyS, ui.KeyEqual} {
		bind(ui.Cmd|ui.Shift, key)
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
func BuildAppMenu(store *appstate.Store, win *mygo.Window) *mygo.Menu {
	click := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { fn() }
	}
	_ = win
	mac := runtime.GOOS == "darwin"
	toggleSettings := click(func() { store.SettingsOpen.Set(!store.SettingsOpen.Peek()) })
	closeItem := func() *mygo.MenuItem { return &mygo.MenuItem{Role: mygo.RoleClose} }

	items := []*mygo.MenuItem{}
	if mac {
		items = append(items, &mygo.MenuItem{Label: tr(store, "app.name"), Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout}, {Label: tr(store, "windowChrome.checkForUpdates"), Click: click(func() { updater.CheckForUpdates() })}, mygo.Separator(), {Label: tr(store, "windowChrome.settings"), Accelerator: "CmdOrCtrl+,", Click: toggleSettings},
			{Label: tr(store, "windowChrome.switchLibrary"), Click: toggleSettings}, mygo.Separator(), {Role: mygo.RoleServices}, mygo.Separator(), {Role: mygo.RoleHide}, {Role: mygo.RoleHideOthers},
			mygo.Separator(), {Role: mygo.RoleQuit},
		}})
	}
	fileItems := []*mygo.MenuItem{
		{Label: tr(store, "windowChrome.import"), Accelerator: "CmdOrCtrl+O", Click: click(func() { promptImport(store) })}, mygo.Separator(),
	}
	if !mac {
		fileItems = append(fileItems, &mygo.MenuItem{Label: tr(store, "windowChrome.switchLibrary"), Click: toggleSettings}, mygo.Separator())
	}
	fileItems = append(fileItems, closeItem())
	if !mac {
		fileItems = append(fileItems, &mygo.MenuItem{Role: mygo.RoleQuit})
	}
	items = append(items, &mygo.MenuItem{Label: tr(store, "windowChrome.file"), Submenu: fileItems},
		&mygo.MenuItem{Label: tr(store, "windowChrome.edit"), Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleUndo}, {Role: mygo.RoleRedo}, mygo.Separator(), {Role: mygo.RoleCut}, {Role: mygo.RoleCopy}, {Role: mygo.RolePaste}, {Role: mygo.RoleSelectAll},
		}},
	)
	if mac {
		items = append(items, &mygo.MenuItem{Label: tr(store, "windowChrome.view"), Submenu: []*mygo.MenuItem{
			{Label: tr(store, "windowChrome.toggleSidebar"), Accelerator: "CmdOrCtrl+B", Click: click(func() { store.SidebarOpen.Set(!store.SidebarOpen.Peek()) })},
			mygo.Separator(), {Role: mygo.RoleToggleFullScreen},
		}})
	}
	items = append(items,
		&mygo.MenuItem{Label: tr(store, "windowChrome.window"), Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleMinimize}, {Role: mygo.RoleZoom}, mygo.Separator(), closeItem(),
		}},
		&mygo.MenuItem{Label: tr(store, "windowChrome.help"), Submenu: []*mygo.MenuItem{
			{Label: tr(store, "windowChrome.copyDebugInfo"), Click: click(func() { copyDebugInfo(store) })}, mygo.Separator(),
		}},
	)
	return mygo.NewMenu(items)
}

func copyDebugInfo(store *appstate.Store) {
	info := []string{"OpenKara " + mygo.App.Version(), runtime.GOOS + " · " + runtime.GOARCH}
	if store != nil && store.Services != nil && store.Services.Config != nil {
		cfg := store.Services.Config.Config()
		info = append(info, string((&cfg).EffectiveExecutionProvider()))
	}
	if store != nil {
		if status := store.RuntimeStatus.Peek(); status.Version != "" {
			info = append(info, status.Version)
		}
		if status := store.RuntimeStatus.Peek(); status.Error != nil && status.Error.Message != "" {
			info = append(info, status.Error.Message)
		}
	}
	base := strings.Join(info, "\n")
	write := func(text string) { go mygo.Clipboard.WriteText(text) }
	if store == nil || store.Services == nil || store.Services.Library == nil {
		write(base)
		return
	}
	store.RunValue("Copy debug info", func(ctx context.Context) (any, error) {
		logs, err := store.Services.Library.CopyDebugLogs(ctx)
		if err != nil {
			return base, nil
		}
		return base + "\n" + tr(store, "settings.about.logFile") + ": " + logs, nil
	}, func(value any) {
		if text, ok := value.(string); ok {
			write(text)
		}
	})
}

// BindFileDrop imports files and folders dropped anywhere on the window. The
// returned function unbinds the handler.
func BindFileDrop(win *mygo.Window, store *appstate.Store) func() {
	if win == nil {
		return func() {}
	}
	return win.OnFileDrop(func(e *mygo.FileDropEvent) {
		ImportPaths(store, append([]string(nil), e.Paths...))
	})
}
