package cdg

const (
	FullWidth     = 300
	FullHeight    = 216
	VisibleWidth  = 288
	VisibleHeight = 192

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
	transparentColor     byte
	hasTransparent       bool
}

// Renderer is the CD+G 300x216 indexed-color framebuffer; ToVisibleRGBA
// applies the usual 288x192 visible crop.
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
	r.lastWasMemoryPreset = false
	r.horizontalFineOffset, r.verticalFineOffset = 0, 0
	r.transparentColor, r.hasTransparent = 0, false
}

func (r *Renderer) ProcessPacket(packet Packet) bool {
	if !packet.IsCDG() {
		r.lastWasMemoryPreset = false
		return false
	}
	instruction := packet.Instruction & 0x3f
	if instruction == cmdMemoryPreset && r.lastWasMemoryPreset && packet.Data[1]&0x0f != 0 {
		return false
	}
	r.lastWasMemoryPreset = instruction == cmdMemoryPreset
	if !packet.IsCDGCommand() {
		return false
	}
	r.apply(packet)
	return true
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
	return s
}

func (r *Renderer) Restore(s RendererSnapshot) {
	if len(r.pixels) != len(s.pixels) {
		r.pixels = make([]byte, len(s.pixels))
	}
	copy(r.pixels, s.pixels)
	r.palette, r.lastWasMemoryPreset = s.palette, s.lastWasMemoryPreset
	r.horizontalFineOffset, r.verticalFineOffset = s.horizontalFineOffset, s.verticalFineOffset
	r.transparentColor, r.hasTransparent = s.transparentColor, s.hasTransparent
}

// ToVisibleRGBA renders the standard 288x192 visible area. Fine scroll
// offsets keep the crop inside the full framebuffer.
func (r *Renderer) ToVisibleRGBA() []byte {
	out := make([]byte, VisibleRGBALen)
	xoff, yoff := borderX+r.horizontalFineOffset, borderY+r.verticalFineOffset
	for y := 0; y < VisibleHeight; y++ {
		for x := 0; x < VisibleWidth; x++ {
			index := r.pixels[(y+yoff)*FullWidth+x+xoff] & 0x0f
			color := r.palette[index]
			color[3] = 255
			if r.hasTransparent && r.transparentColor == index {
				color[3] = 0
			}
			copy(out[(y*VisibleWidth+x)*4:], color[:])
		}
	}
	return out
}

func (r *Renderer) apply(packet Packet) {
	switch packet.Instruction & 0x3f {
	case cmdMemoryPreset:
		r.memoryPreset(packet.Data)
	case cmdBorderPreset:
		r.borderPreset(packet.Data)
	case cmdTileBlock:
		r.tileBlock(packet.Data, false)
	case cmdTileBlockXOR:
		r.tileBlock(packet.Data, true)
	case cmdScrollPreset:
		r.scroll(packet.Data, false)
	case cmdScrollCopy:
		r.scroll(packet.Data, true)
	case cmdDefineTransparent:
		r.defineTransparent(packet.Data)
	case cmdColorsLow:
		r.loadColors(packet.Data, 0)
	case cmdColorsHigh:
		r.loadColors(packet.Data, 8)
	}
}

func fillBytes(b []byte, color byte) {
	for i, old := range b {
		if old != color {
			b[i] = color
		}
	}
}

func (r *Renderer) memoryPreset(data [16]byte) {
	fillBytes(r.pixels, data[0]&0x0f)
}

func (r *Renderer) fillRect(x, y, width, height int, color byte) {
	for row := y; row < y+height; row++ {
		start := row*FullWidth + x
		fillBytes(r.pixels[start:start+width], color)
	}
}

func (r *Renderer) borderPreset(data [16]byte) {
	color := data[0] & 0x0f
	r.fillRect(0, 0, FullWidth, borderY, color)
	r.fillRect(0, FullHeight-borderY, FullWidth, borderY, color)
	r.fillRect(0, borderY, borderX, FullHeight-2*borderY, color)
	r.fillRect(FullWidth-borderX, borderY, borderX, FullHeight-2*borderY, color)
}

func (r *Renderer) tileBlock(data [16]byte, xor bool) {
	color0, color1 := data[0]&0x0f, data[1]&0x0f
	row, column := int(data[2]&0x1f), int(data[3]&0x3f)
	if row >= 18 || column >= 50 {
		return
	}
	for y := 0; y < 12; y++ {
		rowData, py := data[4+y], row*12+y
		for x := 0; x < 6; x++ {
			color := color0
			if rowData&(0x20>>x) != 0 {
				color = color1
			}
			idx := py*FullWidth + column*6 + x
			if xor {
				color ^= r.pixels[idx]
			}
			r.pixels[idx] = color
		}
	}
}

func (r *Renderer) scroll(data [16]byte, copyMode bool) {
	color := data[0] & 0x0f
	hScroll, vScroll := data[1]&0x3f, data[2]&0x3f
	if direction := [4]int{0, 1, -1, 0}[(hScroll&0x30)>>4]; direction != 0 {
		r.shift(-direction*borderX, 0, copyMode, color)
	}
	if direction := [4]int{0, 1, -1, 0}[(vScroll&0x30)>>4]; direction != 0 {
		r.shift(0, -direction*borderY, copyMode, color)
	}
	r.horizontalFineOffset = min(int(hScroll&0x07), 5)
	r.verticalFineOffset = min(int(vScroll&0x0f), 11)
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

func (r *Renderer) loadColors(data [16]byte, offset int) {
	for i := 0; i < 8; i++ {
		low, high := data[i*2], data[i*2+1]
		r.palette[offset+i] = [4]byte{((low >> 2) & 0x0f) * 17, (((low & 0x03) << 2) | ((high >> 4) & 0x03)) * 17, (high & 0x0f) * 17, 255}
	}
}

func (r *Renderer) defineTransparent(data [16]byte) {
	r.transparentColor, r.hasTransparent = data[0]&0x0f, true
}
