package windows

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/model"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestStreamingBrowserIsAccessible(t *testing.T) {
	tester, _, store, _ := newBrowserTester(t, streamingTestSource())
	accesstest.Check(t, tester)
	for _, page := range []string{"Liked songs", "Playlists"} {
		if err := tester.Click(page); err != nil {
			t.Fatal(err)
		}
		tester.Advance(100 * time.Millisecond)
		accesstest.Check(t, tester)
	}
	store.StreamingSessions.Set(map[string]model.StreamingSession{})
	tester.Frame()
	accesstest.Check(t, tester)
}

func TestSearchAndLinkViewsAreAccessible(t *testing.T) {
	store, _ := newTestStore(nil)
	store.StreamingSources.Set([]model.StreamingSource{streamingTestSource()})
	store.SearchQuery.Set("alpha")
	store.YoutubeLinkOpen.Set(true)
	for name, view := range map[string]func(*appstate.Store) ui.Element{"search": GlobalSearchView, "link": YoutubeLinkModal} {
		t.Run(name, func(t *testing.T) {
			tester := ui.NewTester(func() { view(store) }, 900, 700)
			defer tester.Close()
			tester.Frame()
			accesstest.Check(t, tester)
		})
	}
}
