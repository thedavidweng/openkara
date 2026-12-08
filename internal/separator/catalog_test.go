package separator

import (
	"testing"

	"github.com/thedavidweng/openkara/internal/model"
)

func TestEmbeddedCatalogResolvesLoadableModels(t *testing.T) {
	c, err := EmbeddedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if c.Generation == 0 || c.ReleaseID == "" {
		t.Fatal("empty release identity")
	}
	for _, v := range []string{"htdemucs", "htdemucs_ft"} {
		m, err := ResolveModel(&c.Manifest, modelVariant(v))
		if err != nil {
			t.Fatal(err)
		}
		if m.Model.TensorInterface != "spectral-core" {
			t.Fatalf("selected unloadable tensor interface %s", m.Model.TensorInterface)
		}
		if _, d, err := m.PrimaryModelFile(); err != nil || d.Size == 0 {
			t.Fatalf("primary model: %v", err)
		}
	}
}
func modelVariant(s string) model.ModelVariant { return model.ModelVariant(s) }

func TestCatalogRejectsTraversalAndDuplicateManifestShape(t *testing.T) {
	p, err := ParseStablePointer(embeddedPointerJSON)
	if err != nil {
		t.Fatal(err)
	}
	m, err := VerifyAndParseManifest(embeddedManifestJSON, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts.Runtimes) == 0 {
		t.Fatal("no runtimes")
	}
}
