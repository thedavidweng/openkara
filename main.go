//go:build !js

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/ja"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/locales/zh-Hant"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	openkara "github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	desktopui "github.com/thedavidweng/openkara/internal/desktop"
	"github.com/thedavidweng/openkara/internal/i18n"
	openkaralog "github.com/thedavidweng/openkara/internal/logging"
)

var instanceName = "OpenKara"
var sourcehostAllowLoopbackHTTP = false

func init() {
	if name := os.Getenv("OPENKARA_INSTANCE_NAME"); name != "" {
		instanceName = name
	}
}

type fileWindowStateStore struct {
	path     string
	fallback *mygo.WindowState
}

func (s fileWindowStateStore) LoadWindowStates() (map[string]mygo.WindowState, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) && s.fallback != nil {
			return map[string]mygo.WindowState{"main": *s.fallback}, nil
		}
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	states := map[string]mygo.WindowState{}
	if err := json.Unmarshal(data, &states); err != nil {
		return nil, err
	}
	return states, nil
}

func (s fileWindowStateStore) SaveWindowStates(states map[string]mygo.WindowState) error {
	states = maps.Clone(states)
	for key, state := range states {
		state.FullScreen = false
		states[key] = state
	}
	data, err := json.MarshalIndent(states, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func installWindowStateStore(appDataDir string, cfgState *config.WindowState) {
	var fallback *mygo.WindowState
	if cfgState != nil {
		state := mygo.WindowState{Width: cfgState.Width, Height: cfgState.Height, Maximized: cfgState.Maximized}
		if cfgState.X != nil {
			state.X = *cfgState.X
		}
		if cfgState.Y != nil {
			state.Y = *cfgState.Y
		}
		fallback = &state
	}
	mygo.App.SetWindowStateStore(fileWindowStateStore{path: filepath.Join(appDataDir, ".window-state.json"), fallback: fallback})
}

func configureAppLocale(translator *i18n.Translator) {
	locales := translator.SupportedLocales()
	tags := make([]string, 0, len(locales))
	for _, locale := range locales {
		if locale.Code == "en" {
			tags = append(tags, locale.Code)
			break
		}
	}
	for _, locale := range locales {
		if locale.Code != "en" {
			tags = append(tags, locale.Code)
		}
	}
	mygo.App.SetLanguages(tags...)
	if mygo.App.ChosenLocale() != translator.Locale() {
		mygo.App.SetLocale(translator.Locale())
	}
}

const maxPendingLaunchURLs = 8

func appendPendingLaunchURL(pending []string, raw string) []string {
	pending = append(pending, raw)
	if len(pending) > maxPendingLaunchURLs {
		copy(pending, pending[len(pending)-maxPendingLaunchURLs:])
		pending = pending[:maxPendingLaunchURLs]
	}
	return pending
}

// launchOpenFileExtensions mirrors fileAssociations in mygo.config.ts: MyGo
// also forwards command-line files of these types through OnOpenFile.
var launchOpenFileExtensions = []string{"mp3", "flac", "wav", "ogg", "m4a", "aac", "wma", "opus", "aiff", "aif", "zip"}

type launchFileDedupe struct {
	mu     sync.Mutex
	counts map[string]int
}

func newLaunchFileDedupe() *launchFileDedupe {
	return &launchFileDedupe{counts: map[string]int{}}
}

func forwardedLaunchFile(arg, workingDir string) (string, bool) {
	if arg == "" || strings.HasPrefix(arg, "-") || strings.Contains(arg, "://") {
		return "", false
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(arg), "."))
	if !slices.Contains(launchOpenFileExtensions, ext) {
		return "", false
	}
	path := arg
	if !filepath.IsAbs(path) {
		if workingDir == "" {
			return "", false
		}
		path = filepath.Join(workingDir, path)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	return filepath.Clean(path), true
}

func (d *launchFileDedupe) remember(args []string, workingDir string) {
	for _, arg := range args {
		path, ok := forwardedLaunchFile(arg, workingDir)
		if !ok {
			continue
		}
		d.mu.Lock()
		d.counts[path]++
		d.mu.Unlock()
	}
}

func (d *launchFileDedupe) consume(path string) bool {
	path = filepath.Clean(path)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.counts[path] == 0 {
		return false
	}
	d.counts[path]--
	if d.counts[path] == 0 {
		delete(d.counts, path)
	}
	return true
}

func handleSecondInstanceArgs(args []string, workingDir string, ready bool, dedupe *launchFileDedupe, queuePending func([]string), handleArgs func([]string)) {
	resolved := resolveLaunchArgs(args, workingDir)
	dedupe.remember(resolved, workingDir)
	if !ready {
		queuePending(resolved)
		return
	}
	handleArgs(resolved)
}

func resolveLaunchArgs(args []string, workingDir string) []string {
	resolved := append([]string(nil), args...)
	if workingDir == "" {
		return resolved
	}
	for i, arg := range resolved {
		if arg == "" || filepath.IsAbs(arg) || strings.HasPrefix(arg, "-") || strings.Contains(arg, "://") {
			continue
		}
		resolved[i] = filepath.Join(workingDir, arg)
	}
	return resolved
}

func main() {
	if logDir, err := config.LogDir(); err == nil {
		_ = openkaralog.Init(logDir)
	}
	openkara.BeginStartupTrace()
	openkara.TraceStartup("main start")
	for _, arg := range os.Args[1:] {
		if arg == "--version" {
			version := mygo.App.Version()
			if version == "" {
				version = "dev"
			}
			fmt.Printf("OpenKara %s (Go/MyGo)\n", version)
			return
		}
	}

	mygo.App.SetName(instanceName)
	openkara.TraceStartup("app metadata configured")
	mygo.Use(updater.New(updater.Options{Strings: updateStrings}))
	mygo.App.SetOpenFileExtensions(launchOpenFileExtensions...)

	type startupResult struct {
		lockOK bool
		rt     *openkara.Runtime
		err    error
	}
	startupCh := make(chan startupResult, 1)
	go func() {
		if !mygo.App.RequestSingleInstanceLock() {
			startupCh <- startupResult{}
			return
		}
		openkara.TraceStartup("single instance lock acquired")
		rt, err := openkara.NewRuntime(context.Background(), openkara.RuntimeOptions{AppDataDir: os.Getenv("OPENKARA_DATA_DIR"), LibraryRoot: os.Getenv("OPENKARA_LIBRARY_ROOT"), AllowLoopbackHTTP: sourcehostAllowLoopbackHTTP})
		if err == nil {
			openkara.TraceStartup("runtime created")
		}
		startupCh <- startupResult{lockOK: true, rt: rt, err: err}
	}()

	var mu sync.Mutex
	var desktopApp *desktopui.App
	var pendingURLs, pendingFiles []string
	var pendingArgBatches [][]string
	launchArgs := append([]string(nil), os.Args...)
	launchWorkingDir, _ := os.Getwd()
	forwardedLaunchFiles := newLaunchFileDedupe()

	handleURL := func(raw string) {
		if desktopApp != nil {
			desktopApp.HandleDeepLink(raw)
		}
	}
	handleArgs := func(args []string) {
		if desktopApp != nil {
			desktopApp.HandleLaunchArgs(args)
		}
	}

	mygo.App.OnOpenURL(func(raw string) {
		mu.Lock()
		if desktopApp == nil {
			pendingURLs = appendPendingLaunchURL(pendingURLs, raw)
			mu.Unlock()
			return
		}
		mu.Unlock()
		handleURL(raw)
	})
	mygo.App.OnOpenFile(func(path string) {
		if forwardedLaunchFiles.consume(path) {
			return
		}
		mu.Lock()
		if desktopApp == nil {
			pendingFiles = append(pendingFiles, path)
			mu.Unlock()
			return
		}
		mu.Unlock()
		handleArgs([]string{path})
	})
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		if desktopApp != nil && desktopApp.Window != nil && !desktopApp.Window.IsDestroyed() {
			desktopApp.Window.Show()
			desktopApp.Window.Focus()
		}
		// MyGo forwards os.Args[1:], so every entry is a real argument.
		handleSecondInstanceArgs(args, workingDir, desktopApp != nil, forwardedLaunchFiles, func(batch []string) {
			mu.Lock()
			pendingArgBatches = append(pendingArgBatches, batch)
			mu.Unlock()
		}, handleArgs)
	})

	mygo.App.WhenReady(func() {
		openkara.TraceStartup("mygo ready")
		startup := <-startupCh
		if !startup.lockOK {
			mygo.App.Exit(0)
			return
		}
		rt, err := startup.rt, startup.err
		if err != nil {
			log.Printf("openkara: start runtime: %v", err)
			mygo.App.Exit(1)
			return
		}
		openkara.TraceStartup("startup result received")
		configureAppLocale(rt.Services.I18n)
		installWindowStateStore(rt.Services.Config.Dir(), rt.Services.Config.Config().WindowState)
		desktopApp = desktopui.NewApp(rt, mygo.RunOnMain)
		desktopApp.Store.CheckUpdates = updater.CheckForUpdates
		if mygo.Updater.Enabled() {
			automatic := ui.NewSignal(updater.AutomaticDownloads())
			updater.OnChange(func() { automatic.Set(updater.AutomaticDownloads()) })
			ui.Watch(automatic.Get, func(on, _ bool) { updater.SetAutomaticDownloads(on) })
			desktopApp.Store.AutomaticUpdates = automatic
		}
		openkara.TraceStartup("app store created")

		opts := mygo.WindowOptions{
			Title:     "OpenKara",
			Width:     1280,
			Height:    800,
			MinWidth:  680,
			MinHeight: 520,
			Content: ui.View(func() {
				openkara.TraceStartup("root view render start")
				desktopApp.RootView()
				openkara.TraceStartup("root view render done")
			}),
			StateKey: "main",
		}
		if runtime.GOOS == "darwin" {
			opts.TitleBarStyle = mygo.TitleBarHiddenInset
			opts.TitleBarHeight = 48
			opts.Vibrancy = mygo.VibrancySidebar
		} else {
			opts.Frameless = true
		}
		win := mygo.NewWindow(opts)
		openkara.TraceStartup("window created")
		win.OnReadyToShow(func() { openkara.TraceStartup("window ready to show") })
		win.OnShow(func() { openkara.TraceStartup("window shown") })
		desktopApp.AttachWindow(win)
		openkara.TraceStartup("window integration attached")
		time.AfterFunc(2500*time.Millisecond, desktopApp.Store.ShowTactileIntro)
		if len(launchArgs) > 1 {
			handleArgs(launchArgs[1:])
		}
		mu.Lock()
		argBatches := append([][]string(nil), pendingArgBatches...)
		pendingArgBatches = nil
		pending := append([]string(nil), pendingURLs...)
		pendingURLs = nil
		files := append([]string(nil), pendingFiles...)
		pendingFiles = nil
		mu.Unlock()
		for _, batch := range argBatches {
			handleArgs(batch)
		}
		for _, raw := range pending {
			handleURL(raw)
		}
		launchArgFiles := map[string]bool{}
		for _, arg := range launchArgs[1:] {
			launchArgFiles[arg] = true
		}
		for _, path := range files {
			if !launchArgFiles[path] {
				handleArgs([]string{path})
			}
		}
	})

	closeDesktop := func(*mygo.QuitEvent) {
		if desktopApp != nil {
			if err := desktopApp.Close(); err != nil {
				log.Printf("openkara: close runtime: %v", err)
			}
		}
	}
	mygo.App.OnBeforeQuit(closeDesktop)
	mygo.App.OnWillQuit(closeDesktop)

	forwardedLaunchFiles.remember(launchArgs[1:], launchWorkingDir)
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
