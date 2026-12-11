package model

type DebugInfo struct {
	AppVersion             string
	BuildSHA               string
	OS                     string
	Arch                   string
	CatalogGeneration      uint64
	CatalogReleaseID       string
	ModelVariant           string
	ModelState             string
	ModelInstalled         bool
	ModelInstalledVersion  *string
	ModelPinnedVersion     string
	ModelPath              string
	RuntimeState           string
	RuntimeVersion         string
	RuntimeArtifactID      *string
	RuntimeTargetTriple    string
	RuntimePath            string
	ExecutionProvider      string
	ProviderFallbackReason *string
	Language               *string
	LogFile                string
}
