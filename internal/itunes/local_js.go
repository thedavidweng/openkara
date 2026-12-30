//go:build js

package itunes

import "context"

func loadLocalLibrary(context.Context, string) (*LocalLibrary, error) {
	return &LocalLibrary{}, nil
}

func readEmbeddedTagLyrics(string) string          { return "" }
func readEmbeddedCoverArt(string) ([]byte, string) { return nil, "" }
