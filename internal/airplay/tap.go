package airplay

// AudioTap is the non-blocking PCM handoff seam used by the engine wiring.
// The HLS encoder that consumed chunks was part of the removed audience
// bridge, so the current tap deliberately drops samples instead of copying
// dead audio buffers on the playback path.
type AudioTap struct{}

func NewAudioTap(int) *AudioTap                             { return &AudioTap{} }
func (*AudioTap) PushInterleaved(uint32, uint16, []float32) {}
