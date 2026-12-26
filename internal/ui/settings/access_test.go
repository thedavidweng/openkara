package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/accesstest"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

func TestSettingsAreAccessible(t *testing.T) {
	for _, tactile := range []bool{false, true} {
		for _, page := range settingsPages {
			t.Run(string(page.tab), func(t *testing.T) {
				uikit.Tactile.Set(tactile)
				t.Cleanup(func() { uikit.Tactile.Set(false) })
				store := testStore(t)
				libraryFixture(t, store)
				store.SettingsTab.Set(page.tab)
				tester := openSettings(t, store)
				accesstest.Check(t, tester)
				if _, ok := tester.AccessByRole(ui.RoleHeading, store.T(page.labelKey)); !ok {
					t.Error("the page has no heading")
				}
			})
		}
	}
}

func TestSetupIsAccessible(t *testing.T) {
	for name, view := range map[string]func(*appstate.Store) ui.Element{"setup": LibrarySetupView, "missing library": MissingLibraryRecoveryView} {
		t.Run(name, func(t *testing.T) {
			store := testStore(t)
			tester := ui.NewTester(func() { view(store) }, 1100, 800)
			defer tester.Close()
			frame(t, tester)
			accesstest.Check(t, tester)
		})
	}
}
