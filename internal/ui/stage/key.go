package stage

import (
	"fmt"
	"slices"

	"github.com/thedavidweng/openkara/internal/ui/uikit"
)

var (
	majorKeys = []string{"C", "D♭", "D", "E♭", "E", "F", "G♭", "G", "A♭", "A", "B♭", "B"}
	minorKeys = []string{"Cm", "C♯m", "Dm", "E♭m", "Em", "Fm", "F♯m", "Gm", "G♯m", "Am", "B♭m", "Bm"}
	// sameKeys are the other spellings of the names above.
	sameKeys = map[string]string{"C♯": "D♭", "D♯": "E♭", "F♯": "G♭", "G♯": "A♭", "A♯": "B♭", "C♭": "B",
		"D♭m": "C♯m", "D♯m": "E♭m", "G♭m": "F♯m", "A♭m": "G♯m", "A♯m": "B♭m"}
)

// keyValue names the key a song sounds in, moved by semitones from the key it
// was recorded in. Without a known key it shows only the distance.
func keyValue(original *string, semitones int8) string {
	if original != nil {
		name := uikit.KeyName(*original)
		if same, ok := sameKeys[name]; ok && semitones != 0 {
			name = same
		}
		if semitones == 0 {
			return name
		}
		for _, keys := range [][]string{majorKeys, minorKeys} {
			if i := slices.Index(keys, name); i >= 0 {
				return fmt.Sprintf("%s %+d", keys[(i+int(semitones)+24)%12], semitones)
			}
		}
	}
	return fmt.Sprintf("%+d", semitones)
}
