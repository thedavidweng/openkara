package settings

import (
	"testing"
	"time"

	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/phone"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestHostCanStartGuestRequestsSeparatelyAndRetryUnavailableService(t *testing.T) {
	poster := &settingsPoster{}
	service := phone.NewService(phone.Options{})
	t.Cleanup(service.Close)
	store := appstate.NewStore(&app.Services{Phone: service, I18n: i18n.Must("en")}, poster.post)
	tester := openSettings(t, store)
	if err := tester.Click("Phone Remote"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	poster.drain()
	if err := tester.Click("Show guest QR"); err != nil {
		t.Fatal("missing guest QR control in Phone Remote settings")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		poster.drain()
		frame(t, tester)
		if tester.HasText("Connect to a local network and try again.") {
			if status := store.PhoneRemote.Peek(); status.GuestURL != "" || status.Enabled {
				t.Error("failed start showed a QR or enabled the trusted remote")
			}
			if _, ok := tester.Find("Show guest QR"); !ok {
				t.Error("host cannot retry opening guest requests")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no actionable guest startup error in Settings")
}
