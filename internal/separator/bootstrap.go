package separator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thedavidweng/openkara/internal/model"
)

type ModelDescriptor struct {
	Variant          model.ModelVariant
	Filename         string
	FileSHA256       string
	FileSizeBytes    uint64
	DownloadFilename string
	DownloadURL      string
	DownloadSHA256   string
	DownloadSize     uint64
	Archived         bool
	ArtifactID       string
	UpstreamTag      string
	Identity         *InstalledArtifactRecord
	CatalogModel     *CatalogModel
}

func DescriptorFromCatalog(c *VerifiedCatalog, variant model.ModelVariant) (*ModelDescriptor, error) {
	mm, err := ResolveModel(&c.Manifest, variant)
	if err != nil {
		return nil, err
	}
	file, digest, err := mm.PrimaryModelFile()
	if err != nil {
		return nil, err
	}
	return &ModelDescriptor{Variant: variant, Filename: file, FileSHA256: digest.SHA256, FileSizeBytes: digest.Size, DownloadFilename: mm.Filename, DownloadURL: mm.DownloadURL, DownloadSHA256: mm.ArchiveDigest, DownloadSize: mm.ByteSize, Archived: mm.IsArchived(), ArtifactID: mm.ArtifactID, UpstreamTag: mm.Upstream.Tag, Identity: IdentityFromCatalogModel(mm, c), CatalogModel: mm}, nil
}

func DescriptorFor(variant model.ModelVariant) (*ModelDescriptor, error) {
	c, e := EmbeddedCatalog()
	if e != nil {
		return nil, e
	}
	return DescriptorFromCatalog(c, variant)
}
func ManagedModelPathFor(appDataDir string, d *ModelDescriptor) string {
	return filepath.Join(appDataDir, "models", d.Filename)
}
func ManagedModelPath(appDataDir string) string {
	d, e := DescriptorFor(model.ModelVariantHtdemucs)
	if e != nil {
		return filepath.Join(appDataDir, "models")
	}
	return ManagedModelPathFor(appDataDir, d)
}

func verifiedManifestPath(path string) string { return path + ".verified.json" }
func writeVerifiedManifest(path, digest string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	body := fmt.Sprintf(`{"sha256":%q,"size":%d}`, digest, uint64(st.Size()))
	tmp := verifiedManifestPath(path) + ".tmp"
	if err := os.WriteFile(tmp, []byte(body), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, verifiedManifestPath(path))
}
func verifyFileChecksum(path, digest string) (bool, error) {
	sum, err := sha256File(path)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(sum, digest), nil
}
func verifyModelInstall(path, digest string) (bool, error) {
	// Verification sidecars are an optimization only; digest verification is authoritative.
	ok, err := verifyFileChecksum(path, digest)
	if err != nil {
		return false, err
	}
	if ok {
		_ = writeVerifiedManifest(path, digest)
	}
	return ok, nil
}

func ResolveManagedModelInstallation(managedPath, expectedSHA256 string) (ready bool, legacy bool, err error) {
	if _, er := os.Stat(managedPath); os.IsNotExist(er) {
		return false, false, nil
	} else if er != nil {
		return false, false, er
	}
	ok, er := verifyModelInstall(managedPath, expectedSHA256)
	if er != nil {
		return false, false, er
	}
	if ok {
		return true, false, nil
	}
	if id := ReadInstalledIdentity(managedPath); id != nil {
		ok, er = verifyModelInstall(managedPath, id.ArchiveSHA256)
		if er != nil {
			return false, false, er
		}
		if ok {
			return true, false, nil
		}
	}
	return false, true, nil
}

func DeleteModelFile(appDataDir string, variant model.ModelVariant) error {
	d, e := DescriptorFor(variant)
	if e != nil {
		return e
	}
	p := ManagedModelPathFor(appDataDir, d)
	if er := os.Remove(p); er != nil && !os.IsNotExist(er) {
		return er
	}
	_ = os.Remove(verifiedManifestPath(p))
	return DeleteInstalledIdentity(p)
}

func DownloadAndInstallModel(ctx context.Context, client HTTPClient, destination string, d *ModelDescriptor, progress func(uint64, *uint64)) error {
	parent := filepath.Dir(destination)
	if er := os.MkdirAll(parent, 0o755); er != nil {
		return er
	}
	tmp, er := DownloadVerifiedToTemp(ctx, client, d.DownloadURL, d.DownloadSize, d.DownloadSHA256, parent, progress)
	if er != nil {
		return er
	}
	defer os.Remove(tmp)
	if d.Archived {
		kind, er := ArchiveKindForFilename(d.DownloadFilename)
		if er != nil {
			return er
		}
		extract := uniqueTempPath(parent, "model-extract")
		defer os.RemoveAll(extract)
		if _, er = ExtractArchiveSafely(tmp, kind, extract); er != nil {
			return er
		}
		src := filepath.Join(extract, filepath.FromSlash(d.Filename))
		st, er := os.Stat(src)
		if er != nil {
			return fmt.Errorf("archive missing declared model %s: %w", d.Filename, er)
		}
		if uint64(st.Size()) != d.FileSizeBytes {
			return errors.New("extracted model size mismatch")
		}
		sum, er := sha256File(src)
		if er != nil {
			return er
		}
		if !strings.EqualFold(sum, d.FileSHA256) {
			return errors.New("extracted model digest mismatch")
		}
		if er = os.Rename(src, destination); er != nil {
			return er
		}
	} else if er = os.Rename(tmp, destination); er != nil {
		return er
	}
	if er := writeVerifiedManifest(destination, d.FileSHA256); er != nil {
		return er
	}
	return WriteInstalledIdentity(destination, d.Identity)
}

func ModelFileSize(appDataDir string, variant model.ModelVariant) *uint64 {
	d, e := DescriptorFor(variant)
	if e != nil {
		return nil
	}
	st, e := os.Stat(ManagedModelPathFor(appDataDir, d))
	if e != nil {
		return nil
	}
	v := uint64(st.Size())
	return &v
}
