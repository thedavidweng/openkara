package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	openkara "github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
)

var version = "0.23.0"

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
		state := mygo.WindowState{Width: cfgState.Width, Height: cfgState.Height, Maximized: cfgState.Maximized, FullScreen: cfgState.FullScreen}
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

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "--version" {
			fmt.Printf("OpenKara %s (Go/MyGo)\n", version)
			return
		}
	}

	mygo.App.SetName("OpenKara")
	mygo.App.SetVersion(version)
	if err := mygo.App.RegisterURLScheme("openkara"); err != nil {
		log.Printf("openkara: register URL scheme: %v", err)
	}
	mygo.Use(updater.New(updater.Options{}))

	if !mygo.App.RequestSingleInstanceLock() {
		return
	}

	var mu sync.Mutex
	var desktop *openkara.App
	var pendingURLs []string
	launchArgs := append([]string(nil), os.Args...)

	handleURL := func(raw string) {
		if desktop != nil {
			desktop.HandleDeepLink(raw)
		}
	}
	handleArgs := func(args []string) {
		if desktop != nil {
			desktop.HandleLaunchArgs(args)
		}
	}

	mygo.App.OnOpenURL(func(raw string) {
		mu.Lock()
		if desktop == nil {
			pendingURLs = append(pendingURLs, raw)
			mu.Unlock()
			return
		}
		mu.Unlock()
		handleURL(raw)
	})
	mygo.App.OnSecondInstance(func(args []string, _ string) {
		if desktop != nil && desktop.Window != nil && !desktop.Window.IsDestroyed() {
			desktop.Window.Show()
			desktop.Window.Focus()
		}
		if len(args) > 1 {
			handleArgs(args[1:])
		}
	})

	mygo.App.WhenReady(func() {
		rt, err := openkara.NewRuntime(context.Background(), openkara.RuntimeOptions{})
		if err != nil {
			log.Printf("openkara: start runtime: %v", err)
			mygo.App.Exit(1)
			return
		}
		installWindowStateStore(rt.Services.Config.Dir(), rt.Services.Config.Config().WindowState)
		desktop = openkara.NewApp(rt, mygo.RunOnMain)

		opts := mygo.WindowOptions{
			Title:     "OpenKara",
			Width:     1280,
			Height:    800,
			MinWidth:  680,
			MinHeight: 520,
			Content:   ui.View(func() { desktop.RootView() }),
			StateKey:  "main",
		}
		if runtime.GOOS == "darwin" {
			opts.TitleBarStyle = mygo.TitleBarHiddenInset
			opts.TitleBarHeight = 48
			opts.Vibrancy = mygo.VibrancySidebar
		} else {
			opts.Frameless = true
		}
		win := mygo.NewWindow(opts)
		desktop.AttachWindow(win)
		if len(launchArgs) > 1 {
			handleArgs(launchArgs[1:])
		}
		mu.Lock()
		pending := append([]string(nil), pendingURLs...)
		pendingURLs = nil
		mu.Unlock()
		for _, raw := range pending {
			handleURL(raw)
		}
	})

	closeDesktop := func(*mygo.QuitEvent) {
		if desktop != nil {
			if err := desktop.Close(); err != nil {
				log.Printf("openkara: close runtime: %v", err)
			}
		}
	}
	mygo.App.OnBeforeQuit(closeDesktop)
	mygo.App.OnWillQuit(closeDesktop)

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
