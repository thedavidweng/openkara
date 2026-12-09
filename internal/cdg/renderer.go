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

	cmdMemoryPreset      = 1
	cmdBorderPreset      = 2
	cmdTileBlock         = 6
	cmdScrollPreset      = 20
	cmdScrollCopy        = 24
	cmdDefineTransparent = 28
	cmdColorsLow         = 30
	cmdColorsHigh        = 31
	cmdTileBlockXOR      = 38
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
	RendererSnapshot
	scratch []byte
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
	r.horizontalFineOffset, r.verticalFineOffset, r.transparentColor = 0, 0, nil
}

// ProcessPacket applies one packet and reports whether decoder-visible state
// changed. No-op packets intentionally return false so frame versions do not
// advance merely because time passed.
func (r *Renderer) ProcessPacket(packet Packet) bool {
	changed := packet.IsCDG() && r.apply(packet)
	r.lastWasMemoryPreset = packet.IsCDG() && packet.Instruction&0x3f == cmdMemoryPreset
	return changed
}

func (r *Renderer) ProcessRange(packets []Packet, start, end int) bool {
	changed := false
	for start = max(start, 0); start < min(end, len(packets)); start++ {
		changed = r.ProcessPacket(packets[start]) || changed
	}
	return changed
}

func (r *Renderer) Snapshot() RendererSnapshot {
	s := r.RendererSnapshot
	s.pixels = append([]byte(nil), r.pixels...)
	if r.transparentColor != nil {
		v := *r.transparentColor
		s.transparentColor = &v
	}
	return s
}

func (r *Renderer) Restore(s RendererSnapshot) {
	if len(r.pixels) != len(s.pixels) {
		r.pixels = make([]byte, len(s.pixels))
	}
	copy(r.pixels, s.pixels)
	r.palette, r.lastWasMemoryPreset = s.palette, s.lastWasMemoryPreset
	r.horizontalFineOffset, r.verticalFineOffset = s.horizontalFineOffset, s.verticalFineOffset
	r.transparentColor = nil
	if s.transparentColor != nil {
		v := *s.transparentColor
		r.transparentColor = &v
	}
}

func (r *Renderer) writeRGBA(out []byte, width, height, xoff, yoff int) {
	for y := 0; y < height; y++ {
		sy := y + yoff
		for x := 0; x < width; x++ {
			sx := x + xoff
			if sx < 0 || sx >= FullWidth || sy < 0 || sy >= FullHeight {
				continue
			}
			index := r.pixels[sy*FullWidth+sx] & 0x0f
			color := r.palette[index]
			color[3] = 255
			if r.transparentColor != nil && *r.transparentColor == index {
				color[3] = 0
			}
			copy(out[(y*width+x)*4:], color[:])
		}
	}
}

// ToRGBA renders the complete 300x216 indexed framebuffer, including the
// border. Fine scroll offsets affect only the visible crop, not framebuffer
// coordinates.
func (r *Renderer) ToRGBA() []byte {
	out := make([]byte, FullRGBALen)
	r.writeRGBA(out, FullWidth, FullHeight, 0, 0)
	return out
}

// ToVisibleRGBA renders the standard 288x192 visible area, matching the
// cropped output produced by the original Tauri implementation.
func (r *Renderer) ToVisibleRGBA() []byte {
	out := make([]byte, VisibleRGBALen)
	r.writeRGBA(out, VisibleWidth, VisibleHeight, borderX+r.horizontalFineOffset, borderY+r.verticalFineOffset)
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
	}
	return false
}

func fillBytes(b []byte, color byte) bool {
	changed := false
	for i, old := range b {
		if old != color {
			b[i] = color
			changed = true
		}
	}
	return changed
}

func (r *Renderer) memoryPreset(data [16]byte) bool {
	if r.lastWasMemoryPreset && data[1]&0x0f != 0 {
		return false
	}
	return fillBytes(r.pixels, data[0]&0x0f)
}

func (r *Renderer) fillRect(x, y, width, height int, color byte) bool {
	changed := false
	for row := y; row < y+height; row++ {
		start := row*FullWidth + x
		changed = fillBytes(r.pixels[start:start+width], color) || changed
	}
	return changed
}

func (r *Renderer) borderPreset(data [16]byte) bool {
	color := data[0] & 0x0f
	changed := r.fillRect(0, 0, FullWidth, borderY, color)
	changed = r.fillRect(0, FullHeight-borderY, FullWidth, borderY, color) || changed
	changed = r.fillRect(0, borderY, borderX, FullHeight-2*borderY, color) || changed
	changed = r.fillRect(FullWidth-borderX, borderY, borderX, FullHeight-2*borderY, color) || changed
	return changed
}

func (r *Renderer) tileBlock(data [16]byte, xor bool) bool {
	color0, color1 := data[0]&0x0f, data[1]&0x0f
	row, column := int(data[2]&0x1f), int(data[3]&0x3f)
	if row >= 18 || column >= 50 {
		return false
	}
	changed := false
	for y := 0; y < 12; y++ {
		rowData, py := data[4+y], row*12+y
		for x := 0; x < 6; x++ {
			px := column*6 + x
			color := color0
			if rowData&(0x20>>x) != 0 {
				color = color1
			}
			idx := py*FullWidth + px
			if xor {
				color ^= r.pixels[idx]
			}
			if r.pixels[idx] != color {
				r.pixels[idx] = color
				changed = true
			}
		}
	}
	return changed
}

func (r *Renderer) scroll(data [16]byte, copyMode bool) bool {
	color := data[0] & 0x0f
	hScroll, vScroll := data[1]&0x3f, data[2]&0x3f
	hOffset := min(int(hScroll&0x07), 5)
	vOffset := min(int(vScroll&0x0f), 11)
	changed := false
	if command := (hScroll & 0x30) >> 4; command == 1 || command == 2 {
		direction := 1
		if command == 2 {
			direction = -1
		}
		r.shift(-direction*borderX, 0, copyMode, color)
		changed = true
	}
	if command := (vScroll & 0x30) >> 4; command == 1 || command == 2 {
		direction := 1
		if command == 2 {
			direction = -1
		}
		r.shift(0, -direction*borderY, copyMode, color)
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

func (r *Renderer) shift(dx, dy int, copyMode bool, color byte) {
	if len(r.scratch) != len(r.pixels) {
		r.scratch = make([]byte, len(r.pixels))
	}
	for y := 0; y < FullHeight; y++ {
		sy := y + dy
		if copyMode {
			sy = (sy + FullHeight) % FullHeight
		}
		for x := 0; x < FullWidth; x++ {
			sx := x + dx
			if copyMode {
				sx = (sx + FullWidth) % FullWidth
			}
			value := color
			if sx >= 0 && sx < FullWidth && sy >= 0 && sy < FullHeight {
				value = r.pixels[sy*FullWidth+sx]
			}
			r.scratch[y*FullWidth+x] = value
		}
	}
	copy(r.pixels, r.scratch)
}

func (r *Renderer) loadColors(data [16]byte, offset int) bool {
	changed := false
	for i := 0; i < 8; i++ {
		low, high := data[i*2], data[i*2+1]
		color := [4]byte{((low >> 2) & 0x0f) * 17, (((low & 0x03) << 2) | ((high >> 4) & 0x03)) * 17, (high & 0x0f) * 17, 255}
		if index := offset + i; index < len(r.palette) && r.palette[index] != color {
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
