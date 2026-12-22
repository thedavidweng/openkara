package stage

import "testing"

func TestKeyValueNamesTheTransposedKey(t *testing.T) {
	for _, tc := range []struct {
		original  string
		semitones int8
		want      string
	}{
		{"", 0, "+0"}, {"", -2, "-2"},
		{"Bb", 0, "B♭"}, {"C", -1, "B -1"}, {"A#", 2, "C +2"}, {"C#m", 3, "Em +3"}, {"Dbm", -12, "C♯m -12"},
		{"C, D", 1, "+1"},
	} {
		var original *string
		if tc.original != "" {
			original = &tc.original
		}
		if got := keyValue(original, tc.semitones); got != tc.want {
			t.Errorf("keyValue(%q, %d) = %q, want %q", tc.original, tc.semitones, got, tc.want)
		}
	}
}
