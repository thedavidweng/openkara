package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/updater"
	"github.com/egoist/mygo/ui"
	openkara "github.com/thedavidweng/openkara/internal/app"
)

var version = "0.23.0"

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
		desktop = openkara.NewApp(rt, mygo.RunOnMain)

		opts := mygo.WindowOptions{
			Title:     "OpenKara",
			Width:     1280,
			Height:    800,
			MinWidth:  680,
			MinHeight: 520,
			Content:   ui.View(func() { desktop.RootView() }),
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
