package settings

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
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
			if _, ok := tester.Find("Hide guest QR"); !ok {
				t.Error("host cannot cancel the pending guest start")
				return
			}
			if err := tester.Click("Hide guest QR"); err != nil {
				t.Error(err)
				return
			}
			if !drainSettingsUntil(poster, func() bool { return !store.PhoneRemote.Peek().GuestVisible }) {
				t.Error("canceling the pending guest start did not reach Settings")
				return
			}
			frame(t, tester)
			if _, ok := tester.Find("Show guest QR"); !ok {
				t.Error("host cannot retry opening guest requests")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("no actionable guest startup error in Settings")
}

func TestHostChangesGuestPermissionWithoutEnablingPairing(t *testing.T) {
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
	for _, label := range []string{"Full Control", "Requests Only"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("missing %s in Phone Remote settings", label)
		}
		frame(t, tester)
		poster.drain()
		status := service.Status()
		if status.GuestFullControl != (label == "Full Control") || status.GuestURL != "" || status.Enabled {
			t.Fatalf("selecting %s should change only guest permission", label)
		}
	}
}

func TestGuestSessionControlsFollowStatus(t *testing.T) {
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en")}, poster.post)
	store.PhoneRemote.Set(model.PhoneRemoteStatus{Enabled: true})
	tester := openSettings(t, store)
	if err := tester.Click("Phone Remote"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	poster.drain()
	trustedSwitch := func() bool {
		access, ok := tester.AccessByRole(ui.RoleSwitch, "Allow phones to connect")
		return ok && access.Checked
	}
	if !trustedSwitch() {
		t.Fatal("trusted phone switch did not follow its initial enabled state")
	}
	has := func(text string) bool {
		_, ok := tester.Find(text)
		return ok
	}
	for _, tc := range []struct {
		name            string
		status          model.PhoneRemoteStatus
		show, hide, end bool
		hiddenDetail    bool
	}{
		{"inactive", model.PhoneRemoteStatus{Enabled: true}, true, false, false, false},
		{"active visible", model.PhoneRemoteStatus{Enabled: true, GuestActive: true, GuestVisible: true, GuestURL: "https://192.0.2.10:38475/guest/#stage-test"}, false, true, true, false},
		{"active hidden", model.PhoneRemoteStatus{Enabled: true, GuestActive: true}, true, false, true, true},
		{"starting", model.PhoneRemoteStatus{Enabled: true, GuestVisible: true, GuestUnavailable: true}, false, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store.PhoneRemote.Set(tc.status)
			frame(t, tester)
			if got := has("Show guest QR"); got != tc.show {
				t.Errorf("Show guest QR present = %t, want %t", got, tc.show)
			}
			if got := has("Hide guest QR"); got != tc.hide {
				t.Errorf("Hide guest QR present = %t, want %t", got, tc.hide)
			}
			if got := has("End guest session"); got != tc.end {
				t.Errorf("End guest session present = %t, want %t", got, tc.end)
			}
			if got := tester.HasText("QR hidden from the stage. Guests who joined can still request songs."); got != tc.hiddenDetail {
				t.Errorf("hidden detail present = %t, want %t", got, tc.hiddenDetail)
			}
			if !trustedSwitch() {
				t.Error("guest session controls changed the trusted phone switch")
			}
		})
	}
}

func TestEndGuestSessionFromSettingsKeepsPermission(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(cfg *config.AppConfig) { cfg.GuestQRVisible = true }); err != nil {
		t.Fatal(err)
	}
	service := phone.NewService(phone.Options{Config: cfg})
	t.Cleanup(service.Close)
	if err := service.SetGuestFullControl(true); err != nil {
		t.Fatal(err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{Phone: service, I18n: i18n.Must("en")}, poster.post)
	tester := openSettings(t, store)
	if err := tester.Click("Phone Remote"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	poster.drain()
	frame(t, tester)
	store.PhoneRemote.Set(model.PhoneRemoteStatus{GuestActive: true, GuestVisible: true, GuestURL: "https://192.0.2.10:38475/guest/#stage-test", GuestFullControl: true})
	frame(t, tester)
	if err := tester.Click("End guest session"); err != nil {
		t.Fatal(err)
	}
	const endedBody = "Guests were disconnected. Show the guest QR to start a new session."
	if !drainSettingsUntil(poster, func() bool {
		for _, toast := range store.Toasts.Peek() {
			if toast.Message == endedBody {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("guest-ended toast missing: %+v", store.Toasts.Peek())
	}
	frame(t, tester)
	if _, ok := tester.Find("Show guest QR"); !ok {
		t.Error("Settings still offers the ended guest session instead of Show guest QR")
	}
	if _, ok := tester.Find("End guest session"); ok {
		t.Error("Settings still offers End after the guest session ended")
	}
	status := service.Status()
	if status.GuestActive || !status.GuestFullControl || status.Enabled {
		t.Fatalf("ending the guest session changed the wrong phone state: %+v", status)
	}
	reopened, err := config.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Config().GuestQRVisible {
		t.Fatal("ending the guest session left the QR visible in config")
	}
	toasts := store.Toasts.Peek()
	if len(toasts) != 1 || toasts[0].Kind != appstate.ToastSuccess || toasts[0].Title != "End guest session" || toasts[0].Message != endedBody {
		t.Fatalf("guest-ended toast mismatch: %+v", toasts)
	}
}

func TestGuestSessionCommandsApplyInClickOrder(t *testing.T) {
	cfg, err := config.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	service := phone.NewService(phone.Options{Config: cfg})
	t.Cleanup(service.Close)
	store := appstate.NewStore(&app.Services{Phone: service, I18n: i18n.Must("en")}, (&settingsPoster{}).post)
	store.ShowGuestQR()
	if !service.Status().GuestVisible {
		t.Fatal("Show did not apply before the next click")
	}
	store.EndGuestSession()
	if status := service.Status(); status.GuestVisible || status.GuestActive || cfg.Config().GuestQRVisible {
		t.Fatalf("Show then End left the guest session open: %+v", status)
	}
}

func TestHostOpensGuestSourcesAndMicrophoneOneByOne(t *testing.T) {
	poster := &settingsPoster{}
	service := phone.NewService(phone.Options{})
	t.Cleanup(service.Close)
	store := appstate.NewStore(&app.Services{Phone: service, I18n: i18n.Must("en")}, poster.post)
	version := "1"
	store.StreamingSources.Set([]model.StreamingSource{{SourceID: "tube", Name: "Tube", InstalledVersion: &version, Enabled: true, Loaded: true, State: model.SourceReady, Manifest: &model.SourceManifest{Capabilities: []string{"search"}}}})
	tester := openSettings(t, store)
	if err := tester.Click("Phone Remote"); err != nil {
		t.Fatal(err)
	}
	frame(t, tester)
	poster.drain()
	for _, label := range []string{"Tube", "Off"} {
		if err := tester.Click(label); err != nil {
			t.Fatalf("missing %s in Phone Remote settings", label)
		}
		frame(t, tester)
		poster.drain()
	}
	status := service.Status()
	if !slices.Equal(status.GuestSources, []string{model.GuestSourceLibrary, "tube"}) || status.GuestMicrophone != model.GuestMicrophoneOff || status.GuestFullControl {
		t.Fatalf("wrong guest permissions: %+v", status)
	}
}
