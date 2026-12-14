package uikit

import "github.com/egoist/mygo/ui"

// Tactile switches uikit between the classic flat look (false) and the
// tactile one, whose controls carry light, edges and depth. Every surface
// reads it through style.When, so flipping it restyles open windows in place.
var Tactile = ui.NewSignal(false)
