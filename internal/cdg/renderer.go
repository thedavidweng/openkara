package cdg

const (
	FullWidth     = 300
	FullHeight    = 216
	VisibleWidth  = 288
	VisibleHeight = 192

	FullRGBALen    = FullWidth * FullHeight * 4
	VisibleRGBALen = VisibleWidth * VisibleHeight * 4

	borderX = 6
	borderY = 12

	cmdMemoryPreset       = 1
	cmdBorderPreset       = 2
	cmdTileBlock          = 6
	cmdScrollPreset       = 20
	cmdScrollCopy         = 24
	cmdDefineTransparent  = 28
	cmdColorsLow          = 30
	cmdColorsHigh         = 31
	cmdTileBlockXOR       = 38
	maxHorizontalFine     = 5
	maxVerticalFineOffset = 11
)

type RendererSnapshot struct {
	pixels               []byte
	palette              [16][4]byte
	lastWasMemoryPreset  bool
	horizontalFineOffset int
	verticalFineOffset   int
	transparentColor     *byte
}

// Renderer is the CD+G 300x216 indexed-color framebuffer. ToRGBA includes
// the border; ToVisibleRGBA applies the usual 288x192 visible crop.
type Renderer struct {
	pixels               []byte
	palette              [16][4]byte
	lastWasMemoryPreset  bool
	horizontalFineOffset int
	verticalFineOffset   int
	transparentColor     *byte
}

func NewRenderer() *Renderer {
	r := &Renderer{}
	r.Reset()
	return r
}

func (r *Renderer) Reset() {
	if len(r.pixels) != FullWidth*FullHeight {
		r.pixels = make([]byte, FullWidth*FullHeight)
	} else {
		clear(r.pixels)
	}
	r.palette = [16][4]byte{}
	for i := range r.palette {
		r.palette[i][3] = 255
	}
	r.lastWasMemoryPreset = false
	r.horizontalFineOffset = 0
	r.verticalFineOffset = 0
	r.transparentColor = nil
}

// ProcessPacket applies one packet and reports whether decoder-visible state
// changed. No-op packets intentionally return false so frame versions do not
// advance merely because time passed.
func (r *Renderer) ProcessPacket(packet Packet) bool {
	changed := false
	if packet.IsCDG() {
		changed = r.apply(packet)
	}
	r.lastWasMemoryPreset = packet.IsCDG() && packet.Instruction&0x3f == cmdMemoryPreset
	return changed
}

func (r *Renderer) ProcessRange(packets []Packet, start, end int) bool {
	if end > len(packets) {
		end = len(packets)
	}
	if start < 0 {
		start = 0
	}
	changed := false
	for ; start < end; start++ {
		if r.ProcessPacket(packets[start]) {
			changed = true
		}
	}
	return changed
}

func (r *Renderer) Snapshot() RendererSnapshot {
	pixels := append([]byte(nil), r.pixels...)
	var transparent *byte
	if r.transparentColor != nil {
		v := *r.transparentColor
		transparent = &v
	}
	return RendererSnapshot{
		pixels:               pixels,
		palette:              r.palette,
		lastWasMemoryPreset:  r.lastWasMemoryPreset,
		horizontalFineOffset: r.horizontalFineOffset,
		verticalFineOffset:   r.verticalFineOffset,
		transparentColor:     transparent,
	}
}

func (r *Renderer) Restore(snapshot RendererSnapshot) {
	if len(r.pixels) != len(snapshot.pixels) {
		r.pixels = make([]byte, len(snapshot.pixels))
	}
	copy(r.pixels, snapshot.pixels)
	r.palette = snapshot.palette
	r.lastWasMemoryPreset = snapshot.lastWasMemoryPreset
	r.horizontalFineOffset = snapshot.horizontalFineOffset
	r.verticalFineOffset = snapshot.verticalFineOffset
	if snapshot.transparentColor != nil {
		v := *snapshot.transparentColor
		r.transparentColor = &v
	} else {
		r.transparentColor = nil
	}
}

func (r *Renderer) colorAt(x, y int) [4]byte {
	if x < 0 || x >= FullWidth || y < 0 || y >= FullHeight {
		return [4]byte{}
	}
	index := r.pixels[y*FullWidth+x] & 0x0f
	color := r.palette[index]
	if r.transparentColor != nil && *r.transparentColor == index {
		color[3] = 0
	} else {
		color[3] = 255
	}
	return color
}

// ToRGBA renders the complete 300x216 indexed framebuffer, including the
// border. Fine scroll offsets affect only the visible crop, not framebuffer
// coordinates.
func (r *Renderer) ToRGBA() []byte {
	out := make([]byte, FullRGBALen)
	for y := 0; y < FullHeight; y++ {
		for x := 0; x < FullWidth; x++ {
			color := r.colorAt(x, y)
			dst := (y*FullWidth + x) * 4
			copy(out[dst:dst+4], color[:])
		}
	}
	return out
}

// ToVisibleRGBA renders the standard 288x192 visible area, matching the
// cropped output produced by the original Tauri implementation.
func (r *Renderer) ToVisibleRGBA() []byte {
	out := make([]byte, VisibleRGBALen)
	for y := 0; y < VisibleHeight; y++ {
		sourceY := y + borderY + r.verticalFineOffset
		if sourceY >= FullHeight {
			continue
		}
		for x := 0; x < VisibleWidth; x++ {
			sourceX := x + borderX + r.horizontalFineOffset
			if sourceX >= FullWidth {
				continue
			}
			color := r.colorAt(sourceX, sourceY)
			dst := (y*VisibleWidth + x) * 4
			copy(out[dst:dst+4], color[:])
		}
	}
	return out
}

func (r *Renderer) apply(packet Packet) bool {
	switch packet.Instruction & 0x3f {
	case cmdMemoryPreset:
		return r.memoryPreset(packet.Data)
	case cmdBorderPreset:
		return r.borderPreset(packet.Data)
	case cmdTileBlock:
		return r.tileBlock(packet.Data, false)
	case cmdTileBlockXOR:
		return r.tileBlock(packet.Data, true)
	case cmdScrollPreset:
		return r.scroll(packet.Data, false)
	case cmdScrollCopy:
		return r.scroll(packet.Data, true)
	case cmdDefineTransparent:
		return r.defineTransparent(packet.Data)
	case cmdColorsLow:
		return r.loadColors(packet.Data, 0)
	case cmdColorsHigh:
		return r.loadColors(packet.Data, 8)
	default:
		return false
	}
}

func (r *Renderer) memoryPreset(data [16]byte) bool {
	color := data[0] & 0x0f
	repeat := data[1] & 0x0f
	if r.lastWasMemoryPreset && repeat != 0 {
		return false
	}
	changed := false
	for i := range r.pixels {
		if r.pixels[i] != color {
			r.pixels[i] = color
			changed = true
		}
	}
	return changed
}

func (r *Renderer) borderPreset(data [16]byte) bool {
	color := data[0] & 0x0f
	changed := false
	for y := 0; y < FullHeight; y++ {
		if y < borderY || y >= FullHeight-borderY {
			for x := 0; x < FullWidth; x++ {
				changed = r.setPixel(x, y, color) || changed
			}
			continue
		}
		for x := 0; x < borderX; x++ {
			changed = r.setPixel(x, y, color) || changed
			changed = r.setPixel(FullWidth-1-x, y, color) || changed
		}
	}
	return changed
}

func (r *Renderer) setPixel(x, y int, color byte) bool {
	idx := y*FullWidth + x
	if r.pixels[idx] == color {
		return false
	}
	r.pixels[idx] = color
	return true
}

func (r *Renderer) tileBlock(data [16]byte, xor bool) bool {
	color0 := data[0] & 0x0f
	color1 := data[1] & 0x0f
	row := int(data[2] & 0x1f)
	column := int(data[3] & 0x3f)
	if row >= 18 || column >= 50 {
		return false
	}
	top := row * 12
	left := column * 6
	changed := false
	for y := 0; y < 12; y++ {
		rowData := data[4+y]
		py := top + y
		if py >= FullHeight {
			continue
		}
		for x := 0; x < 6; x++ {
			px := left + x
			if px >= FullWidth {
				continue
			}
			color := color0
			if rowData&(0x20>>x) != 0 {
				color = color1
			}
			idx := py*FullWidth + px
			newValue := color
			if xor {
				newValue = r.pixels[idx] ^ color
			}
			if r.pixels[idx] != newValue {
				r.pixels[idx] = newValue
				changed = true
			}
		}
	}
	return changed
}

func (r *Renderer) scroll(data [16]byte, copyMode bool) bool {
	color := data[0] & 0x0f
	hScroll := data[1] & 0x3f
	vScroll := data[2] & 0x3f
	hCommand := (hScroll & 0x30) >> 4
	hOffset := min(int(hScroll&0x07), maxHorizontalFine)
	vCommand := (vScroll & 0x30) >> 4
	vOffset := min(int(vScroll&0x0f), maxVerticalFineOffset)
	changed := false
	if hCommand == 2 {
		r.scrollHorizontal(-1, copyMode, color)
		changed = true
	} else if hCommand == 1 {
		r.scrollHorizontal(1, copyMode, color)
		changed = true
	}
	if vCommand == 2 {
		r.scrollVertical(-1, copyMode, color)
		changed = true
	} else if vCommand == 1 {
		r.scrollVertical(1, copyMode, color)
		changed = true
	}
	if hOffset != r.horizontalFineOffset {
		r.horizontalFineOffset = hOffset
		changed = true
	}
	if vOffset != r.verticalFineOffset {
		r.verticalFineOffset = vOffset
		changed = true
	}
	return changed
}

func (r *Renderer) scrollHorizontal(direction int, copyMode bool, color byte) {
	next := make([]byte, FullWidth*FullHeight)
	for y := 0; y < FullHeight; y++ {
		for x := 0; x < FullWidth; x++ {
			dst := y*FullWidth + x
			sourceX := -1
			if direction < 0 {
				if x+6 < FullWidth {
					sourceX = x + 6
				} else if copyMode {
					sourceX = x + 6 - FullWidth
				}
			} else {
				if x >= 6 {
					sourceX = x - 6
				} else if copyMode {
					sourceX = x + FullWidth - 6
				}
			}
			if sourceX >= 0 {
				next[dst] = r.pixels[y*FullWidth+sourceX]
			} else {
				next[dst] = color
			}
		}
	}
	r.pixels = next
}

func (r *Renderer) scrollVertical(direction int, copyMode bool, color byte) {
	next := make([]byte, FullWidth*FullHeight)
	for y := 0; y < FullHeight; y++ {
		sourceY := -1
		if direction < 0 {
			if y+12 < FullHeight {
				sourceY = y + 12
			} else if copyMode {
				sourceY = y + 12 - FullHeight
			}
		} else {
			if y >= 12 {
				sourceY = y - 12
			} else if copyMode {
				sourceY = y + FullHeight - 12
			}
		}
		for x := 0; x < FullWidth; x++ {
			dst := y*FullWidth + x
			if sourceY >= 0 {
				next[dst] = r.pixels[sourceY*FullWidth+x]
			} else {
				next[dst] = color
			}
		}
	}
	r.pixels = next
}

func (r *Renderer) loadColors(data [16]byte, offset int) bool {
	changed := false
	for i := 0; i < 8; i++ {
		low := data[i*2]
		high := data[i*2+1]
		red := (low >> 2) & 0x0f
		green := ((low & 0x03) << 2) | ((high >> 4) & 0x03)
		blue := high & 0x0f
		color := [4]byte{red * 17, green * 17, blue * 17, 255}
		index := offset + i
		if index < len(r.palette) && r.palette[index] != color {
			r.palette[index] = color
			changed = true
		}
	}
	return changed
}

func (r *Renderer) defineTransparent(data [16]byte) bool {
	color := data[0] & 0x0f
	if r.transparentColor != nil && *r.transparentColor == color {
		return false
	}
	r.transparentColor = &color
	return true
}
