package lyrics

import (
	"slices"
	"testing"
)

func TestNormalizeAMLLNameDropsCreditsAndVersions(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		"  Song \t Title ":              "song title",
		"Song (feat. Guest)":            "song",
		"Song [ft. Guest] (Live)":       "song",
		"Song feat. Guest":              "song",
		"Song FEATURING Guest":          "song",
		"Song (with Guest)":             "song",
		"Song with Guest":               "song with guest",
		"Featherweight":                 "featherweight",
		"Lift Me Up":                    "lift me up",
		"Song (Official Music Video)":   "song",
		"Song [Lyric Video]":            "song",
		"Song (Remastered 2020)":        "song",
		"Song (Off-Vocal)":              "song",
		"Song (Re-recorded)":            "song",
		"(Remaster) Song":               "song",
		"Song (Officially Missing You)": "song (officially missing you)",
		"Song (Part 2)":                 "song (part 2)",
		"Song (Live":                    "song (live",
		"Ｓｏｎｇ （Live）":                   "song",
		"忘れたくない (feat. Guest) (Live)":   "忘れたくない",
	} {
		if got := normalizeAMLLName(in); got != want {
			t.Errorf("normalizeAMLLName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSplitAMLLArtists(t *testing.T) {
	for in, want := range map[string][]string{
		"":                         nil,
		"One, Two / Three & Four":  {"one", "two", "three", "four"},
		"One;Two+Three":            {"one", "two", "three"},
		"One x Two × Three":        {"one", "two", "three"},
		"One feat. Two with Three": {"one", "two", "three"},
		"Charli xcx":               {"charli xcx"},
		"Daft Punk":                {"daft punk"},
		" , Lead":                  {"lead"},
		"宇多田ヒカル & Ｇｕｅｓｔ":           {"宇多田ヒカル", "guest"},
	} {
		if got := splitAMLLArtists(in); !slices.Equal(got, want) {
			t.Errorf("splitAMLLArtists(%q) = %q, want %q", in, got, want)
		}
	}
}
