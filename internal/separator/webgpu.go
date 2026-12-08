package separator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const webgpuPluginRecord = "webgpu.json"

func webgpuLibraryName() string {
	switch runtime.GOOS {
	case "windows":
		return "onnxruntime_providers_webgpu.dll"
	case "darwin":
		return "libonnxruntime_providers_webgpu.dylib"
	default:
		return "libonnxruntime_providers_webgpu.so"
	}
}

func verifyWebGPUPlugin(dir string, plugin *CatalogPlugin) (string, error) {
	library := ""
	paths := make([]string, 0, len(plugin.ExtractedFileDigests))
	for raw := range plugin.ExtractedFileDigests {
		path, err := sanitizeMemberPath(raw)
		if err != nil || path != raw {
			return "", fmt.Errorf("invalid WebGPU plugin path %q", raw)
		}
		paths = append(paths, path)
		if filepath.Base(path) == webgpuLibraryName() {
			if library != "" {
				return "", errors.New("multiple WebGPU provider libraries in plugin")
			}
			library = path
		}
	}
	if library == "" {
		return "", errors.New("WebGPU provider library missing from plugin")
	}
	if _, err := VerifyExtractedFiles(dir, plugin.ExtractedFileDigests, paths); err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.FromSlash(library)), nil
}

func writeWebGPUPluginRecord(runtimeDir string, plugin *CatalogPlugin) error {
	data, err := json.Marshal(plugin)
	if err != nil {
		return err
	}
	tmp := filepath.Join(runtimeDir, webgpuPluginRecord+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(runtimeDir, webgpuPluginRecord))
}

func InstallWebGPUPlugin(ctx context.Context, client HTTPClient, runtimeDir string, plugin *CatalogPlugin, progress func(uint64, *uint64)) error {
	if plugin == nil {
		return nil
	}
	dest := filepath.Join(runtimeDir, "webgpu")
	if st, err := os.Stat(dest); err == nil && st.IsDir() {
		if _, err := verifyWebGPUPlugin(dest, plugin); err == nil {
			return writeWebGPUPluginRecord(runtimeDir, plugin)
		}
	}
	archive, err := DownloadVerifiedToTemp(ctx, client, plugin.DownloadURL, plugin.ByteSize, plugin.ArchiveDigest, runtimeDir, progress)
	if err != nil {
		return err
	}
	defer os.Remove(archive)
	kind, err := ArchiveKindForFilename(plugin.Filename)
	if err != nil {
		return err
	}
	staging := uniqueTempPath(runtimeDir, "webgpu-staging")
	defer os.RemoveAll(staging)
	extracted, err := ExtractArchivePreservingRoot(archive, kind, staging)
	if err != nil {
		return err
	}
	if _, err := VerifyExtractedFiles(staging, plugin.ExtractedFileDigests, extracted); err != nil {
		return err
	}
	if _, err := verifyWebGPUPlugin(staging, plugin); err != nil {
		return err
	}
	_ = os.RemoveAll(dest)
	if err := os.Rename(staging, dest); err != nil {
		return err
	}
	return writeWebGPUPluginRecord(runtimeDir, plugin)
}

func runtimeInstallDirForLibrary(runtimePath string) string {
	for dir := filepath.Dir(runtimePath); ; dir = filepath.Dir(dir) {
		if st, err := os.Stat(filepath.Join(dir, RuntimeRecordFilename)); err == nil && !st.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
	}
}

func registerWebGPUPlugin(rt *ortRuntime, runtimePath string) error {
	runtimeDir := runtimeInstallDirForLibrary(runtimePath)
	if runtimeDir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(runtimeDir, webgpuPluginRecord))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var plugin CatalogPlugin
	if err := json.Unmarshal(data, &plugin); err != nil {
		return err
	}
	if plugin.Provider != "webgpu" || plugin.TargetTriple != CurrentTargetTriple() {
		return errors.New("WebGPU plugin does not match this platform")
	}
	library, err := verifyWebGPUPlugin(filepath.Join(runtimeDir, "webgpu"), &plugin)
	if err != nil {
		return err
	}
	return rt.registerEP("WebGPU", library)
}

func assignedWebGPU(backend InferenceBackend) bool {
	ort, ok := backend.(*ORTBackend)
	if !ok {
		return true
	}
	for _, provider := range ort.AssignedProviders() {
		if strings.EqualFold(provider, "WebGpuExecutionProvider") {
			return true
		}
	}
	return false
}
