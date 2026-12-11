package phone

import (
	"encoding/binary"
	"math"
)

const (
	micProtocolVersion = 1
	minSampleRate      = 8_000
	maxSampleRate      = 192_000
	maxPCMFrameBytes   = 64 * 1024
)

func decodePCM16LE(data []byte) []float32 {
	count := len(data) / 2
	samples := make([]float32, 0, count)
	for index := 0; index+1 < len(data); index += 2 {
		sample := int16(binary.LittleEndian.Uint16(data[index : index+2]))
		samples = append(samples, float32(sample)/32768)
	}
	return samples
}

func encodePCM16LE(samples []float32) []byte {
	data := make([]byte, len(samples)*2)
	for index, sample := range samples {
		value := int16(math.Round(float64(max(-1, min(1, sample)) * 32767)))
		binary.LittleEndian.PutUint16(data[index*2:index*2+2], uint16(value))
	}
	return data
}
