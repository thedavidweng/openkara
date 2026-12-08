package windows

import (
	"fmt"
	"image"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
	"github.com/thedavidweng/openkara/internal/ui/uistate"
)

// MonitorManager enumerates desktop displays and owns the fullscreen audience
// window. The audience window shares AppStore in process; no IPC mirroring is
// needed.
type MonitorManager struct {
	store *uistate.AppStore

	mu             sync.Mutex
	AudienceWindow *mygo.Window
	displays       func() []mygo.Display
	newWindow      func(mygo.WindowOptions) *mygo.Window
}

func NewMonitorManager(store *uistate.AppStore) *MonitorManager {
	return &MonitorManager{
		store:     store,
		displays:  func() []mygo.Display { return mygo.Screen.Displays() },
		newWindow: func(o mygo.WindowOptions) *mygo.Window { return mygo.NewWindow(o) },
	}
}

// SetDisplayProvider is primarily useful in tests and in composition roots
// that wrap platform display enumeration.
func (m *MonitorManager) SetDisplayProvider(provider func() []mygo.Display) {
	m.mu.Lock()
	m.displays = provider
	m.mu.Unlock()
}

// StartDisplayWatch refreshes monitors now and whenever MyGo reports a display
// change. The returned function stops the watch.
func (m *MonitorManager) StartDisplayWatch() func() {
	m.Refresh()
	return mygo.Screen.OnDisplaysChanged(m.Refresh)
}

func (m *MonitorManager) Refresh() {
	m.mu.Lock()
	provider := m.displays
	m.mu.Unlock()
	if provider == nil {
		return
	}
	monitors := monitorInfos(provider())
	m.store.Monitors.Set(monitors)
	if m.store.ActiveMonitorID.Peek() == "" {
		m.store.ActiveMonitorID.Set(defaultMonitorID(monitors))
	}
}

func monitorInfos(displays []mygo.Display) []model.MonitorInfo {
	out := make([]model.MonitorInfo, 0, len(displays))
	for i, d := range displays {
		label := strings.TrimSpace(d.Label)
		if label == "" {
			label = fmt.Sprintf("Display %d", i+1)
		}
		out = append(out, model.MonitorInfo{
			ID:          fmt.Sprintf("%d", d.ID),
			Label:       label,
			Index:       i,
			Width:       d.Bounds.Width,
			Height:      d.Bounds.Height,
			ScaleFactor: d.ScaleFactor,
			Primary:     d.Primary,
			Internal:    d.Internal,
		})
	}
	return out
}

// defaultMonitorID prefers the second display when it is external (the common
// projector/TV arrangement), then any external display, then the first display.
func defaultMonitorID(monitors []model.MonitorInfo) string {
	if len(monitors) == 0 {
		return ""
	}
	if len(monitors) > 1 && !monitors[1].Internal {
		return monitors[1].ID
	}
	for _, monitor := range monitors {
		if !monitor.Internal && !monitor.Primary {
			return monitor.ID
		}
	}
	for _, monitor := range monitors {
		if !monitor.Internal {
			return monitor.ID
		}
	}
	return monitors[0].ID
}

func (m *MonitorManager) monitor(id string) (mygo.Display, bool) {
	m.mu.Lock()
	provider := m.displays
	m.mu.Unlock()
	if provider == nil {
		return mygo.Display{}, false
	}
	displays := provider()
	if id == "" {
		id = defaultMonitorID(monitorInfos(displays))
	}
	for _, d := range displays {
		if fmt.Sprintf("%d", d.ID) == id {
			return d, true
		}
	}
	if len(displays) > 0 {
		return displays[0], true
	}
	return mygo.Display{}, false
}

// OpenAudience opens the audience stage fullscreen on the requested monitor,
// replacing an audience window that is already open.
func (m *MonitorManager) OpenAudience(monitorID string) error {
	display, ok := m.monitor(monitorID)
	if !ok {
		return fmt.Errorf("no connected monitor")
	}
	m.CloseAudience()

	var win *mygo.Window
	content := ui.View(func() {
		AudienceView(m.store)
		ui.Effect(func() {
			if !m.store.FullscreenOpen.Get() && win != nil {
				win.Close()
			}
		})
	})
	m.mu.Lock()
	newWindow := m.newWindow
	m.mu.Unlock()
	if newWindow == nil {
		return fmt.Errorf("no window factory")
	}
	win = newWindow(mygo.WindowOptions{
		Title:           "OpenKara Audience",
		X:               display.Bounds.X,
		Y:               display.Bounds.Y,
		Width:           max(1, display.Bounds.Width),
		Height:          max(1, display.Bounds.Height),
		FullScreen:      true,
		Frameless:       true,
		BackgroundColor: "#000000",
		Content:         content,
	})
	win.OnClosed(func() {
		m.mu.Lock()
		current := m.AudienceWindow == win
		if current {
			m.AudienceWindow = nil
		}
		m.mu.Unlock()
		if current {
			m.store.FullscreenOpen.Set(false)
		}
	})
	m.mu.Lock()
	m.AudienceWindow = win
	m.mu.Unlock()
	actualMonitorID := fmt.Sprintf("%d", display.ID)
	m.store.ActiveMonitorID.Set(actualMonitorID)
	m.store.FullscreenOpen.Set(true)
	win.SetFullScreen(true)
	win.Show()
	return nil
}

func (m *MonitorManager) CloseAudience() {
	m.mu.Lock()
	win := m.AudienceWindow
	m.AudienceWindow = nil
	m.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
	m.store.FullscreenOpen.Set(false)
}

func (m *MonitorManager) ToggleAudience(monitorID string) error {
	m.mu.Lock()
	open := m.AudienceWindow != nil
	m.mu.Unlock()
	if open {
		m.CloseAudience()
		return nil
	}
	return m.OpenAudience(monitorID)
}

// MonitorPickerButton is the toolbar control that chooses the audience display.
func MonitorPickerButton(store *uistate.AppStore, mgr *MonitorManager) ui.Element {
	theme := uikit.DarkTheme()
	open := ui.NewSignal(false)
	button := uikit.Button(theme, "Audience", uikit.ButtonOptions{
		Variant:   uikit.ButtonSecondary,
		Size:      uikit.ButtonSmall,
		Icon:      uikit.IconMonitor,
		Tooltip:   "Choose audience display",
		AriaLabel: "Choose audience display",
		OnClick: func() {
			mgr.Refresh()
			open.Set(!open.Peek())
		},
	})
	ui.Popover(button, open, func(panel ui.Element) {
		panel.Style(style.MinWidth(240), style.Padding(8), style.Background(theme.SurfaceOverlay), style.BorderColor(theme.Border))
		ui.Text("Audience display").Style(style.FontWeight(style.Semibold), style.TextColor(theme.Text), style.Padding(4, 6))
		ui.Show(func() bool { return len(store.Monitors.Get()) == 0 }, func() {
			ui.Text("No external display found").Style(style.TextColor(theme.TextMuted), style.FontSize(theme.Type.Small), style.Padding(4, 6))
		})
		ui.For(store.Monitors, func(m model.MonitorInfo) string { return m.ID }, func(monitor model.MonitorInfo) {
			label := fmt.Sprintf("%s · %d×%d", monitor.Label, monitor.Width, monitor.Height)
			if monitor.Primary {
				label += " · primary"
			}
			row := uikit.Button(theme, label, uikit.ButtonOptions{Variant: uikit.ButtonGhost, Size: uikit.ButtonSmall, OnClick: func() {
				open.Set(false)
				if err := mgr.OpenAudience(monitor.ID); err != nil {
					store.ReportError("Open audience display", err)
				}
			}})
			row.Style(style.Width(style.Fill), style.Justify(style.Start))
			if monitor.ID == store.ActiveMonitorID.Peek() {
				row.Style(style.Background(theme.AccentSoft))
			}
		})
		ui.Show(store.FullscreenOpen, func() {
			uikit.Button(theme, "Close audience window", uikit.ButtonOptions{Variant: uikit.ButtonDanger, Size: uikit.ButtonSmall, OnClick: func() {
				open.Set(false)
				mgr.CloseAudience()
			}}).Style(style.Width(style.Fill))
		})
	})
	return button
}

// AudienceView is the black fullscreen stage shown to the audience. It reads
// the shared store directly and reacts to lyrics, playback and CDG signals.
func AudienceView(store *uistate.AppStore) ui.Element {
	theme := uikit.DarkTheme()
	controls := ui.NewSignal(true)
	root := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(style.Hex("#000000")))
	root.Label("Audience karaoke stage")
	cdgBitmap := ui.NewSignalFunc[*ui.Bitmap](nil, nil)
	ui.Watch(func() uint64 {
		if frame := store.CdgFrame.Get(); validAudienceCdgFrame(frame) {
			return frame.FrameVersion
		}
		return 0
	}, func(version, _ uint64) {
		if version == 0 {
			cdgBitmap.Set(nil)
			return
		}
		cdgBitmap.Set(audienceCdgBitmap(store.CdgFrame.Peek()))
	})

	var cancelHide func()
	wake := func() {
		controls.Set(true)
		if cancelHide != nil {
			cancelHide()
		}
		cancelHide = ui.Current().After(3*time.Second, func() { controls.Set(false) })
	}
	ui.OnCleanup(func() {
		if cancelHide != nil {
			cancelHide()
		}
	})
	root.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerMove || ev.Kind == ui.PointerPress {
			wake()
		}
	})

	root.Children(func() {
		stage := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill))
		stage.Label("Audience visuals")
		stage.Draw(func(p *ui.Painter, r ui.Rect) {
			drawAudienceStage(p, r, store, cdgBitmap.Peek())
			p.AnimationFrameRate(30)
		})
		ui.Effect(func() {
			_ = store.Playback.Get()
			_ = store.CdgFrame.Get()
			_ = store.Lyrics.Get()
			_ = store.LyricsFontSize.Get()
			_ = store.LyricsOffsetMs.Get()
			_ = store.LyricsAlign.Get()
			_ = store.LyricsRomanization.Get()
			_ = store.PlainTextPage.Get()
			stage.Repaint()
		})

		bar := ui.Row().Style(
			style.Position(style.Absolute), style.Left(32), style.Right(32), style.Bottom(24),
			style.Align(style.Center), style.Gap(14), style.Padding(14, 18), style.Radius(18),
			style.Background(style.RGBA(4, 6, 12, 0.78)), style.BorderWidth(1), style.BorderColor(style.RGBA(255, 255, 255, 0.14)),
		)
		bar.Hidden(func() bool { return !controls.Get() })
		bar.Children(func() {
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPrevious, AriaLabel: "Back 5 seconds", OnClick: func() {
				pos := store.Playback.Peek().PositionMS
				store.Seek(pos - min(pos, 5000))
			}})
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconPlay, AriaLabel: "Play or pause", OnClick: store.TogglePlayback}).Children(func() {
				ui.Show(func() bool { return store.Playback.Get().IsPlaying }, func() {
					uikit.Icon(uikit.IconPause, 16)
				})
			})
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconNext, AriaLabel: "Forward 5 seconds", OnClick: func() {
				store.Seek(store.Playback.Peek().PositionMS + 5000)
			}})
			ui.Column().Style(style.Grow(1), style.Gap(5)).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(8)).Children(func() {
					ui.Text(func() string {
						if song := store.CurrentSong.Get(); song != nil {
							title, artist := "Untitled", ""
							if song.Title != nil {
								title = *song.Title
							}
							if song.Artist != nil {
								artist = *song.Artist
							}
							if artist != "" {
								return title + " — " + artist
							}
							return title
						}
						return "No song selected"
					}).Style(style.TextColor(style.Hex("#FFFFFF")), style.FontSize(15), style.FontWeight(style.Semibold), style.Grow(1))
					ui.Text(func() string { return playbackTimeLabel(store.Playback.Get()) }).Style(style.TextColor(style.RGBA(255, 255, 255, 0.66)), style.FontSize(12))
				})
				uikit.ProgressBar(theme, func() float64 {
					p := store.Playback.Get()
					if p.DurationMS == nil || *p.DurationMS == 0 {
						return 0
					}
					return float64(p.PositionMS) / float64(*p.DurationMS)
				}).Style(style.Width(style.Fill))
			})
			uikit.Button(theme, "", uikit.ButtonOptions{Variant: uikit.ButtonIcon, Icon: uikit.IconClose, AriaLabel: "Close audience window", OnClick: func() {
				store.FullscreenOpen.Set(false)
			}})
		})
	})

	ui.Shortcut(0, ui.KeyEscape, func() { store.FullscreenOpen.Set(false) })
	ui.Shortcut(0, ui.KeySpace, store.TogglePlayback)
	ui.Shortcut(0, ui.KeyLeft, func() {
		pos := store.Playback.Peek().PositionMS
		store.Seek(pos - min(pos, 5000))
	})
	ui.Shortcut(0, ui.KeyRight, func() { store.Seek(store.Playback.Peek().PositionMS + 5000) })
	cancelHide = ui.Current().After(3*time.Second, func() { controls.Set(false) })
	return root
}

func playbackTimeLabel(p model.PlaybackSnapshot) string {
	duration := uint64(0)
	if p.DurationMS != nil {
		duration = *p.DurationMS
	}
	return formatMS(p.PositionMS) + " / " + formatMS(duration)
}

func formatMS(ms uint64) string {
	total := ms / 1000
	return fmt.Sprintf("%d:%02d", total/60, total%60)
}

func validAudienceCdgFrame(frame *model.CdgFrame) bool {
	return frame != nil && frame.Width > 0 && frame.Height > 0 && len(frame.RGBA) >= frame.Width*frame.Height*4
}

func audienceCdgBitmap(frame *model.CdgFrame) *ui.Bitmap {
	if !validAudienceCdgFrame(frame) {
		return nil
	}
	img := image.NewRGBA(image.Rect(0, 0, frame.Width, frame.Height))
	copy(img.Pix, frame.RGBA[:frame.Width*frame.Height*4])
	return ui.NewBitmap(img)
}

func drawAudienceStage(p *ui.Painter, r ui.Rect, store *uistate.AppStore, bitmap *ui.Bitmap) {
	p.Fill(r, style.Hex("#000000"), 0)
	if bitmap != nil {
		box := r
		box.H = max(0, box.H-92)
		p.Image(bitmap, box, ui.Contain)
		return
	}
	doc := store.Lyrics.Peek()
	if doc == nil || len(doc.Lines) == 0 {
		drawCenteredAudienceText(p, r, "Select a song", 30, style.RGBA(255, 255, 255, 0.48))
		return
	}
	position := int64(store.Playback.Peek().PositionMS) + store.LyricsOffsetMs.Peek() + doc.OffsetMS
	if position < 0 {
		position = 0
	}
	if doc.Timing == model.LyricsTimingPlain {
		drawPlainLyrics(p, r, doc, store.PlainTextPage.Peek(), position, store.LyricsFontSize.Peek(), store.LyricsAlign.Peek())
		return
	}
	drawTimedLyrics(p, r, doc, uint64(position), store.Playback.Peek(), store.LyricsFontSize.Peek(), store.LyricsRomanization.Peek(), store.LyricsAlign.Peek(), store.LyricsBlur.Peek())
}

func drawCenteredAudienceText(p *ui.Painter, r ui.Rect, text string, size float32, color style.Color) {
	layout := p.ShapeText(text, style.Of(style.FontSize(size), style.FontWeight(style.Semibold)), r.W-80)
	p.Text(layout, r.X+(r.W-layout.Width)/2, r.Y+(r.H-layout.Height)/2-30, color)
}

func activeLyricLine(lines []model.LyricLine, position uint64) int {
	active := -1
	for i, line := range lines {
		if line.TimeMS <= position {
			active = i
		} else {
			break
		}
	}
	return active
}

func lyricLineEnd(lines []model.LyricLine, index int, playback model.PlaybackSnapshot) uint64 {
	line := lines[index]
	end := line.TimeMS + 3000
	if len(line.Words) > 0 {
		end = max(end, line.Words[len(line.Words)-1].EndMS)
	}
	if index+1 < len(lines) && lines[index+1].TimeMS > line.TimeMS {
		end = max(end, lines[index+1].TimeMS)
	}
	if playback.DurationMS != nil && index == len(lines)-1 {
		end = max(end, *playback.DurationMS)
	}
	return end
}

// sweepProgress is the fraction of a word-timed line that should be swept.
// It is text-length weighted rather than glyph-width weighted; painting clips
// the already-shaped full line, which keeps shaping correct for all scripts.
func sweepProgress(line model.LyricLine, position uint64, lineEnd uint64) float32 {
	if position < line.TimeMS {
		return 0
	}
	if len(line.Words) == 0 {
		if lineEnd <= line.TimeMS {
			return 1
		}
		return min(1, float32(position-line.TimeMS)/float32(lineEnd-line.TimeMS))
	}
	total := 0
	for _, word := range line.Words {
		total += max(1, len([]rune(word.Text)))
	}
	done := 0
	for _, word := range line.Words {
		weight := max(1, len([]rune(word.Text)))
		if position < word.TimeMS {
			break
		}
		if position >= word.EndMS {
			done += weight
			continue
		}
		if word.EndMS > word.TimeMS {
			part := float32(position-word.TimeMS) / float32(word.EndMS-word.TimeMS)
			return min(1, (float32(done)+part*float32(weight))/float32(total))
		}
		done += weight
	}
	return min(1, float32(done)/float32(total))
}

func romanization(line model.LyricLine) string {
	if line.Roman != nil && *line.Roman != "" {
		return *line.Roman
	}
	parts := make([]string, 0, len(line.Words))
	for _, word := range line.Words {
		if word.Roman != nil && *word.Roman != "" {
			parts = append(parts, *word.Roman)
		}
	}
	return strings.Join(parts, " ")
}

func drawTimedLyrics(p *ui.Painter, r ui.Rect, doc *model.LyricsDocument, position uint64, playback model.PlaybackSnapshot, fontSize float32, showRoman bool, alignment config.LyricsAlignment, blurInactive bool) {
	lines := doc.Lines
	active := activeLyricLine(lines, position)
	if active < 0 {
		active = 0
	}
	if fontSize <= 0 {
		fontSize = 44
	}
	fontSize = max(fontSize*1.25, 42)
	inactiveColor := style.RGBA(255, 255, 255, 0.35)
	if blurInactive {
		inactiveColor = inactiveColor.Alpha(0.20)
	}
	activeColor := style.Hex("#FFFFFF")
	sweptColor := style.RGBA(255, 255, 255, 0.45)
	lineHeight := fontSize * 1.45
	centerY := r.Y + r.H*0.48

	for slot := -1; slot <= 1; slot++ {
		index := active + slot
		if index < 0 || index >= len(lines) {
			continue
		}
		line := lines[index]
		y := centerY + float32(slot)*lineHeight*1.75
		size := fontSize
		color := inactiveColor
		if slot != 0 {
			size *= 0.62
		}
		textStyle := style.Of(style.FontSize(size), style.FontWeight(style.Bold))
		maxW := r.W - 96
		layout := p.ShapeText(line.Text, textStyle, maxW)
		x := r.X + (r.W-layout.Width)/2
		if alignment == config.LyricsAlignmentLeft {
			x = r.X + 64
		}
		if slot == 0 {
			end := lyricLineEnd(lines, index, playback)
			progress := sweepProgress(line, position, end)
			color = activeColor
			p.Text(layout, x, y, activeColor)
			if progress > 0 {
				p.Clip(ui.Rect{X: x, Y: y, W: layout.Width * progress, H: layout.Height}, 0, func() {
					p.Text(layout, x, y, sweptColor)
				})
			}
			if showRoman {
				if roman := romanization(line); roman != "" {
					romanLayout := p.ShapeText(roman, style.Of(style.FontSize(size*0.38), style.FontWeight(style.Medium)), maxW)
					rx := r.X + (r.W-romanLayout.Width)/2
					if alignment == config.LyricsAlignmentLeft {
						rx = x
					}
					p.Text(romanLayout, rx, y+layout.Height+8, style.RGBA(255, 255, 255, 0.62))
				}
			}
		} else {
			p.Text(layout, x, y, color)
		}
	}
}

func drawPlainLyrics(p *ui.Painter, r ui.Rect, doc *model.LyricsDocument, page model.PlainTextPageState, position int64, fontSize float32, alignment config.LyricsAlignment) {
	lines := doc.Lines
	if len(lines) == 0 {
		return
	}
	visible := append([]int(nil), page.VisibleLines...)
	if len(visible) == 0 {
		active := activeLyricLine(lines, uint64(max(0, position)))
		if active < 0 {
			active = 0
		}
		for i := active - 1; i <= active+2 && len(visible) < 4; i++ {
			if i >= 0 && i < len(lines) {
				visible = append(visible, i)
			}
		}
	}
	if fontSize <= 0 {
		fontSize = 42
	}
	lineHeight := fontSize * 1.42
	y := r.Y + (r.H-lineHeight*float32(len(visible)))/2 - 30
	activeIndex := page.ActiveLineIndex
	if activeIndex < 0 {
		activeIndex = activeLyricLine(lines, uint64(max(0, position)))
	}
	for _, index := range visible {
		if index < 0 || index >= len(lines) {
			continue
		}
		color := style.RGBA(255, 255, 255, 0.34)
		weight := style.Medium
		if index == activeIndex {
			color = style.Hex("#FFFFFF")
			weight = style.Bold
		} else if index < activeIndex {
			color = style.RGBA(255, 255, 255, 0.45)
		}
		layout := p.ShapeText(lines[index].Text, style.Of(style.FontSize(fontSize), style.FontWeight(weight)), r.W-96)
		x := r.X + (r.W-layout.Width)/2
		if alignment == config.LyricsAlignmentLeft {
			x = r.X + 64
		}
		p.Text(layout, x, y, color)
		y += lineHeight
	}
}

func minU64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}
