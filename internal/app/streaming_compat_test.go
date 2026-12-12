package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/thedavidweng/openkara/internal/credentials"
	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/sourcehost"
)

func TestTauriStreamingSourceLayoutCarriesIntoGoHost(t *testing.T) {
	_, appDir := prepareTauriFixture(t)
	dataRoot := filepath.Join(appDir, "streaming-sources")
	host, err := sourcehost.New(sourcehost.Options{DataRoot: dataRoot, Credentials: credentials.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	sources, err := host.ListSources(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]model.StreamingSource{}
	for _, source := range sources {
		byID[source.SourceID] = source
	}
	fixture := byID["fixture"]
	if fixture.State != model.SourceReady || !fixture.Enabled || !fixture.Loaded || fixture.InstalledVersion == nil || *fixture.InstalledVersion != "1.0.0" {
		t.Fatalf("installed Tauri package did not carry over: %+v", fixture)
	}
	if fixture.RegistryID == nil || *fixture.RegistryID != "org.example.registry" || fixture.PackageID == nil || *fixture.PackageID != "org.openkara.fixture" || fixture.OwnerBinding != "registry:org.example.registry/org.openkara.fixture" {
		t.Fatalf("registry ownership did not carry over: %+v", fixture)
	}
	var description struct {
		SourceID       string `json:"source_id"`
		PackageID      string `json:"package_id"`
		PackageVersion string `json:"package_version"`
	}
	if err := host.CallSource(context.Background(), "fixture", "describe", nil, &description); err != nil {
		t.Fatalf("migrated Tauri package did not describe: %v", err)
	}
	if description.SourceID != "fixture" || description.PackageID != "org.openkara.fixture" || description.PackageVersion != "1.0.0" {
		t.Fatalf("migrated Tauri package described the wrong identity: %+v", description)
	}
	legacy := byID["legacy"]
	if legacy.State != model.SourceUpdateRequired || legacy.LastError == nil || legacy.LastError.Code != "replacement_required" {
		t.Fatalf("retired Tauri source did not carry over: %+v", legacy)
	}
	notice := host.ReplacementNotice()
	if len(notice) != 1 || notice[0].SourceID != "legacy" || notice[0].Name != "Legacy Streaming Source" {
		t.Fatalf("replacement notice did not carry over: %+v", notice)
	}
	market, err := host.MarketEntries(context.Background())
	if err != nil || len(market) != 1 || market[0].Installed == nil || market[0].Installed.Version != "1.0.0" {
		t.Fatalf("cached registry did not reconnect to the migrated install: %+v %v", market, err)
	}
	if data, err := os.ReadFile(filepath.Join(dataRoot, "source-storage", "fixture.json")); err != nil || string(data) != `{"account_id":"same-account-id"}` {
		t.Fatalf("source storage was not preserved: %q %v", data, err)
	}
	stateData, err := os.ReadFile(filepath.Join(dataRoot, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Generation int `json:"generation"`
	}
	if err := json.Unmarshal(stateData, &state); err != nil || state.Generation != 4 {
		t.Fatalf("migrated state is not generation 4: %v %s", err, stateData)
	}
	reopened, err := sourcehost.New(sourcehost.Options{DataRoot: dataRoot, Credentials: credentials.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	again, err := os.ReadFile(filepath.Join(dataRoot, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(stateData) {
		t.Fatal("opening the migrated host rewrote state a second time")
	}
	if len(reopened.ReplacementNotice()) != 1 {
		t.Fatal("replacement notice did not survive reopen")
	}
}
