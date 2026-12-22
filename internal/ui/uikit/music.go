package uikit

import "strings"

// KeyName writes a musical key such as "C#m" or "Bb" with its own signs.
func KeyName(key string) string { return strings.NewReplacer("#", "♯", "b", "♭").Replace(key) }
