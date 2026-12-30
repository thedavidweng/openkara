package shell

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	"github.com/thedavidweng/openkara/internal/model"
)

func TestLanguagesFieldStartsFromWhatWasFound(t *testing.T) {
	store := testStore()
	chosen := ui.NewSignalFunc[[]string](nil, nil)
	song := &model.Song{Languages: []string{"yue"}}
	tt := ui.NewTester(func() { languagesField(store, chosen, song) }, 420, 700)
	defer tt.Close()
	pick := func(label, item string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click(item); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tt.Frame()
	accesstest.Check(t, tt)
	if err := tt.Click("Lyrics Language: Cantonese"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Mandarin") {
		t.Fatalf("Mandarin is missing next to Cantonese: %v", tt.Texts())
	}
	if err := tt.Click("English"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := chosen.Peek(); !slices.Equal(got, []string{"yue", "en"}) {
		t.Fatalf("chosen = %v", got)
	}
	pick("Lyrics Language: Cantonese, English", "Auto-detect")
	if got := chosen.Peek(); got != nil || !tt.HasText("Cantonese") {
		t.Fatalf("chosen = %v, texts %v", got, tt.Texts())
	}
}
