package windows

import (
	"sync"

	"github.com/egoist/mygo/style"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func withLock(mu *sync.Mutex, fn func()) {
	mu.Lock()
	defer mu.Unlock()
	fn()
}

func lockedValue[T any](mu *sync.Mutex, fn func() T) T {
	mu.Lock()
	defer mu.Unlock()
	return fn()
}

// toolbarButtonStyle is the shared 28px ghost toolbar shell. Active-state
// attributes are supplied by the caller so each button can keep its own exact
// accent or popover-open appearance.
func toolbarButtonStyle(theme uikit.Theme, active func() bool, activeAttrs ...style.Attr) style.Attr {
	return style.Of(
		style.Width(28), style.MinWidth(28), style.Height(28), style.MinHeight(28),
		style.Padding(0), style.Gap(0), style.Radius(9.75), style.BorderWidth(0), style.Background(style.Transparent),
		style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Cursor(style.CursorPointer),
		style.When(active, activeAttrs...),
		style.When(not(active),
			style.TextColor(theme.TextDim),
			style.Hover(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
			style.Pressed(style.Background(theme.GhostHover), style.TextColor(theme.Text)),
		),
	)
}

func nonEmptyPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
