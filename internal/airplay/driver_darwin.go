package airplay

import (
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ebitengine/purego/objc"
)

type darwinDriver struct {
	mu                 sync.Mutex
	writer             *hlsWriter
	player, picker     objc.ID
	root, playlistURL  string
	generation         uint64
	attachedGeneration uint64
	muted              bool
}

func newPlatformDriver() streamDriver { return &darwinDriver{} }

func (d *darwinDriver) Start(root, playlistURL string, generation uint64) error {
	if err := loadAVFoundation(); err != nil {
		return err
	}
	return pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.startLocked(root, playlistURL, generation)
	})
}

func (d *darwinDriver) startLocked(root, playlistURL string, generation uint64) error {
	d.closeWriterLocked()
	clearStreamFiles(root)
	d.root, d.playlistURL, d.generation = root, playlistURL, generation
	writer, err := newHLSWriter(root, playlistURL, generation, d.attachPlayerItem)
	if err != nil {
		return err
	}
	d.writer = writer
	return nil
}

func clearStreamFiles(root string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "audience-video") {
			_ = os.Remove(filepath.Join(root, entry.Name()))
		}
	}
}

func (d *darwinDriver) Restart(generation uint64) error {
	return pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.root == "" || d.playlistURL == "" {
			return fmt.Errorf("airplay: cannot restart before the stream starts")
		}
		return d.startLocked(d.root, d.playlistURL, generation)
	})
}

func (d *darwinDriver) Stop() {
	_ = pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.closeWriterLocked()
		return nil
	})
}

func (d *darwinDriver) closeWriterLocked() {
	if d.writer != nil {
		d.writer.close()
		d.writer = nil
	}
	if d.player != 0 {
		avSend(d.player, "replaceCurrentItemWithPlayerItem:", objc.ID(0))
	}
	d.attachedGeneration = 0
}

func (d *darwinDriver) WriteTick(img *image.RGBA, pcm []float32) error {
	return pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.writer == nil {
			return nil
		}
		return d.writer.writeTick(img, pcm)
	})
}

func (d *darwinDriver) ensurePlayerLocked() {
	if d.player != 0 {
		return
	}
	d.player = avSend(avSend(avClass("AVPlayer"), "alloc"), "init")
	if d.player == 0 {
		return
	}
	avSend(d.player, "setAllowsExternalPlayback:", true)
	avSend(d.player, "setActionAtItemEnd:", 2) // AVPlayerActionAtItemEndNone
	avSend(d.player, "setAutomaticallyWaitsToMinimizeStalling:", false)
	avSend(d.player, "setMuted:", true)
	d.muted = true
}

func (d *darwinDriver) attachPlayerItem() {
	_ = pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.writer == nil || d.playlistURL == "" || d.attachedGeneration == d.generation {
			return nil
		}
		d.writer.mu.Lock()
		ready := d.writer.readyLocked()
		d.writer.mu.Unlock()
		if !ready {
			return nil
		}
		d.ensurePlayerLocked()
		if d.player == 0 {
			return nil
		}
		playlistURL := avSend(avClass("NSURL"), "URLWithString:", nsString(fmt.Sprintf("%s?generation=%d", d.playlistURL, d.generation)))
		if playlistURL == 0 {
			return nil
		}
		item := avSend(avClass("AVPlayerItem"), "playerItemWithURL:", playlistURL)
		if item == 0 {
			return nil
		}
		avSend(item, "setPreferredForwardBufferDuration:", 2.0)
		avSend(item, "setCanUseNetworkResourcesForLiveStreamingWhilePaused:", true)
		avSend(d.player, "replaceCurrentItemWithPlayerItem:", item)
		avSend(d.player, "play")
		d.attachedGeneration = d.generation
		d.setMutedLocked(!objc.Send[bool](d.player, selector("isExternalPlaybackActive")))
		return nil
	})
}

func (d *darwinDriver) setMutedLocked(muted bool) {
	if d.player == 0 || d.muted == muted {
		return
	}
	avSend(d.player, "setMuted:", muted)
	d.muted = muted
}

func (d *darwinDriver) Status() driverStatus {
	var status driverStatus
	_ = pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.player != 0 {
			status.ExternalActive = objc.Send[bool](d.player, selector("isExternalPlaybackActive"))
			d.setMutedLocked(!status.ExternalActive)
			if item := avSend(d.player, "currentItem"); item != 0 {
				status.ItemReady = objc.Send[int](item, selector("status")) == 1 // AVPlayerItemStatusReadyToPlay
				if nativeError := avSend(item, "error"); nativeError != 0 {
					status.Failed = true
					status.Detail = goString(avSend(nativeError, "localizedDescription"))
				}
			}
			status.Playing = objc.Send[int](d.player, selector("timeControlStatus")) == 2 // AVPlayerTimeControlStatusPlaying
			if !status.Failed {
				if nativeError := avSend(d.player, "error"); nativeError != 0 {
					status.Failed = true
					status.Detail = goString(avSend(nativeError, "localizedDescription"))
				}
			}
		}
		if !status.Failed && d.writer != nil {
			if writerStatus := objc.Send[int](d.writer.writer, selector("status")); writerStatus == writerStatusFailed || writerStatus == writerStatusCancel {
				err := writerFailure(d.writer.writer, "HLS writing failed")
				status.Failed, status.Detail = true, err.Error()
			}
		}
		return nil
	})
	return status
}

func (d *darwinDriver) SyncRoutePicker(window uintptr, frame PickerFrame, mounted bool) {
	if window == 0 || loadAVFoundation() != nil {
		return
	}
	_ = pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		if !mounted {
			if d.picker != 0 {
				avSend(d.picker, "removeFromSuperview")
				releaseObject(&d.picker)
			}
			return nil
		}
		d.ensurePlayerLocked()
		nativeWindow := objc.ID(window)
		content := avSend(nativeWindow, "contentView")
		if content == 0 {
			return nil
		}
		bounds := objc.Send[nativeRect](content, selector("bounds"))
		y := frame.Y
		if !objc.Send[bool](content, selector("isFlipped")) {
			y = bounds.H - frame.Y - frame.H
		}
		nativeFrame := nativeRect{X: frame.X, Y: y, W: frame.W, H: frame.H}
		if d.picker == 0 {
			d.picker = avf.msgInitRect(avSend(avClass("AVRoutePickerView"), "alloc"), selector("initWithFrame:"), nativeFrame)
			if d.picker == 0 {
				return nil
			}
			avSend(d.picker, "setRoutePickerButtonBordered:", false)
		} else {
			avf.msgSetRect(d.picker, selector("setFrame:"), nativeFrame)
		}
		avSend(d.picker, "setPlayer:", d.player)
		if avSend(d.picker, "superview") != content {
			avSend(d.picker, "removeFromSuperview")
			avSend(content, "addSubview:", d.picker)
		}
		return nil
	})
}

func (d *darwinDriver) Close() {
	_ = pooled(func() error {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.closeWriterLocked()
		if d.picker != 0 {
			avSend(d.picker, "removeFromSuperview")
			releaseObject(&d.picker)
		}
		releaseObject(&d.player)
		return nil
	})
}
