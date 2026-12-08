// Package deps pins direct dependencies consumed by later rewrite phases so
// go.mod records the complete frozen dependency contract from Phase 1.
package deps

import (
	_ "github.com/MoeForge/moejs"
	_ "github.com/dhowden/tag"
	_ "golang.org/x/image/webp"
	_ "golang.org/x/text/language"
	_ "modernc.org/sqlite"
	_ "rsc.io/qr"
)
