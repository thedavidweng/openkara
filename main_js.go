//go:build js

package main

import (
	"bufio"
	"context"
	"log"
	"net"
	"os"
	"strconv"
	"syscall/js"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/plugins/automation"
	"github.com/egoist/mygo/ui"
	openkara "github.com/thedavidweng/openkara/internal/app"
	desktopui "github.com/thedavidweng/openkara/internal/desktop"
)

func queryParam(name string) string {
	v := js.Global().Get("URLSearchParams").New(js.Global().Get("location").Get("search")).Call("get", name)
	if v.IsNull() || v.IsUndefined() {
		return ""
	}
	return v.String()
}

func notifyPage(kind string) {
	js.Global().Call("postMessage", map[string]any{"type": kind})
}

// The website preview runs the real app in a worker (website/preview/worker.js)
// against the sample library that the worker unpacks into the in-memory
// filesystem before start. The song from ?song= is loaded paused at ?t=
// milliseconds, so the first frame matches the poster; the page then starts and
// pauses playback as the demo scrolls into and out of view through
// openkaraPreview.
func main() {
	mygo.App.SetName("OpenKara")
	if locale := queryParam("lang"); locale != "" {
		mygo.App.SetLocale(locale)
	}
	mygo.App.WhenReady(func() {
		rt, err := openkara.NewRuntime(context.Background(), openkara.RuntimeOptions{
			AppDataDir:  os.Getenv("OPENKARA_DATA_DIR"),
			LibraryRoot: os.Getenv("OPENKARA_LIBRARY_ROOT"),
		})
		if err != nil {
			log.Printf("openkara preview: start runtime: %v", err)
			notifyPage("openkara-preview-failed")
			return
		}
		desktopApp := desktopui.NewApp(rt, mygo.RunOnMain)
		if queryParam("sidebar") == "0" {
			desktopApp.Store.SidebarOpen.Set(false)
		}
		win := mygo.NewWindow(mygo.WindowOptions{
			Title:     "OpenKara",
			Width:     1280,
			Height:    800,
			Frameless: true,
			Content: ui.View(func() {
				// MyGo's browser menus are elements of the page, which a worker has none of.
				ui.Current().SetMenuPresentation(ui.PopoverMenus)
				desktopApp.RootView()
			}),
		})
		// Closing the only window would leave the page a blank demo.
		win.OnClose(func(e *mygo.CloseEvent) { e.PreventDefault() })
		desktopApp.AttachWindow(win)
		desktopApp.StartBackground()
		go runPreview(rt, desktopApp)
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// serveAccess connects the page to MyGo's automation plugin, which reads the
// elements assistive technology would and acts on them: MyGo tells browsers
// nothing of what it draws. Its socket is in Go's in-memory network. Requests
// go through openkaraPreview.ask as lines of JSON, and answers come back to
// previewAnswer in the same order.
func serveAccess(api js.Value) {
	path := os.Getenv("MYGO_AUTOMATION")
	conn, err := net.Dial("unix", path)
	for err != nil {
		time.Sleep(10 * time.Millisecond)
		conn, err = net.Dial("unix", path)
	}
	requests := make(chan string, 64)
	api.Set("ask", js.FuncOf(func(_ js.Value, args []js.Value) any { requests <- args[0].String(); return nil }))
	go func() {
		for request := range requests {
			if _, err := conn.Write([]byte(request + "\n")); err != nil {
				log.Printf("openkara preview: accessibility: %v", err)
				return
			}
		}
	}()
	answers := bufio.NewReader(conn)
	for {
		answer, err := answers.ReadString('\n')
		if err != nil {
			log.Printf("openkara preview: accessibility: %v", err)
			return
		}
		js.Global().Call("previewAnswer", answer)
	}
}

func runPreview(rt *openkara.Runtime, desktopApp *desktopui.App) {
	store := desktopApp.Store
	ctx := context.Background()

	// The sidebar's Separated count reads statuses that the desktop fills in
	// as separations finish; publish the cached stems of the sample library.
	if rt.Services != nil && rt.Services.Separator != nil {
		if statuses, err := rt.Services.Separator.AllStatuses(ctx); err == nil {
			store.Dispatch(func() { store.SeparationProgress.Set(statuses) })
		}
	}

	song := queryParam("song")
	if song != "" && rt.Services != nil && rt.Services.Audio != nil {
		var start uint64
		if t, err := strconv.ParseUint(queryParam("t"), 10, 64); err == nil {
			start = t
		}
		engine := rt.Services.Audio
		var err error
		for attempt := 0; attempt < 50; attempt++ {
			if _, err = engine.Load(ctx, song, start, false); err == nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		// The poster stays up on the site, and the Pages deploy stops instead
		// of publishing an empty app.
		if err != nil {
			log.Printf("openkara preview: load song: %v", err)
			notifyPage("openkara-preview-failed")
			return
		}
	}

	// The page's pause holds the song until its play. A visitor who pauses in
	// the app keeps it paused when the demo scrolls back into view.
	held := true
	setPlaying := func(want bool) {
		if rt.Services == nil || rt.Services.Audio == nil {
			return
		}
		engine := rt.Services.Audio
		snapshot, err := engine.Snapshot(ctx)
		switch {
		case err != nil:
		case want && held:
			held = false
			_, err = engine.Play(ctx)
		case !want && snapshot.IsPlaying:
			held = true
			_, err = engine.Pause(ctx)
		}
		if err != nil {
			log.Printf("openkara preview: playback: %v", err)
		}
	}
	commands := make(chan bool, 8)
	api := js.Global().Get("Object").New()
	api.Set("play", js.FuncOf(func(js.Value, []js.Value) any { commands <- true; return nil }))
	api.Set("pause", js.FuncOf(func(js.Value, []js.Value) any { commands <- false; return nil }))
	js.Global().Set("openkaraPreview", api)
	go serveAccess(api)

	// The worker reports the demo ready once its frame is on the screen.
	js.Global().Call("previewLoaded")

	for want := range commands {
		setPlaying(want)
	}
}
