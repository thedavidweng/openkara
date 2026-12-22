package settings

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/thedavidweng/openkara/internal/app"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/sourcehost"
	appstate "github.com/thedavidweng/openkara/internal/ui/state"
)

func TestSourceUpdateShowsTheAccessItAdds(t *testing.T) {
	downloads := 0
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/registry.json" {
			downloads++
		}
		fmt.Fprint(w, strings.Replace(registryDocument(server.URL), `"protocol_majors"`, `"media_origins":["https://media.example.com"],"capabilities":["search","lyrics"],"protocol_majors"`, 1))
	}))
	defer server.Close()
	root := filepath.Join(t.TempDir(), "streaming-sources")
	writeSourceHostState(t, root, server.URL+"/registry.json")
	path := filepath.Join(root, "state.json")
	state, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	installed := `"sources":{"testsource":{"owner_binding":"registry:org.test.registry/org.test.package","enabled":true,"registry_id":"org.test.registry","package_id":"org.test.package","active":{"manifest":{"source_id":"testsource","package_id":"org.test.package","name":"Test Source","version":"2.0.0","capabilities":["search"]}}}}`
	if err := os.WriteFile(path, []byte(strings.Replace(string(state), `"sources":{}`, installed, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	host, err := sourcehost.New(sourcehost.Options{DataRoot: root, HTTP: registryTestHTTP{client: server.Client()}, AllowLoopbackHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := host.RefreshRegistries(context.Background()); err != nil {
		t.Fatal(err)
	}
	poster := &settingsPoster{}
	store := appstate.NewStore(&app.Services{I18n: i18n.Must("en"), SourceHost: host}, poster.post)
	confirming := ui.NewSignal[*confirmRequest](nil)
	tester := ui.NewTester(func() { localConfirmDialog(store, confirming) }, 700, 480)
	defer tester.Close()
	updateSource(store, "testsource", confirming)
	if !drainSettingsUntil(poster, func() bool { return confirming.Peek() != nil }) {
		t.Fatal("the update did not ask for the access it adds")
	}
	frame(t, tester)
	texts := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{"Review new access", "https://media.example.com", "lyrics", "Allow and update"} {
		if !strings.Contains(texts, want) {
			t.Fatalf("missing %q in %s", want, texts)
		}
	}
	if downloads != 0 {
		t.Fatal("the update downloaded before the user allowed it")
	}
}
