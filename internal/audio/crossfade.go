package audio

import "math"

const CrossfadeMinMS uint32 = 500

// EqualPowerGains returns outgoing/incoming gains for a zero-based overlap
// frame using the same cosine/sine law as the established renderer.
func EqualPowerGains(overlapIndex, totalOverlapFrames uint64) (float32, float32) {
	if totalOverlapFrames <= 1 {
		return 0, 1
	}
	t := float64(overlapIndex) / float64(totalOverlapFrames-1)
	angle := t * math.Pi / 2
	return float32(math.Cos(angle)), float32(math.Sin(angle))
}

// EffectiveOverlapFrames applies the Rust overlap bounds: at most half of
// either track, at most the outgoing remainder, and never below the 500ms
// gapless-transition floor. All frame counts are in the same rate units.
func EffectiveOverlapFrames(configuredDurationMS uint32, sampleRate uint32, outgoingTotalFrames, incomingTotalFrames, outgoingRemainingFrames uint64) (uint64, bool) {
	if sampleRate == 0 {
		return 0, false
	}
	configured := (uint64(configuredDurationMS)*uint64(sampleRate) + 500) / 1000
	effective := min(configured, outgoingTotalFrames/2, incomingTotalFrames/2, outgoingRemainingFrames)
	minimum := (uint64(CrossfadeMinMS)*uint64(sampleRate) + 500) / 1000
	if effective < minimum {
		return 0, false
	}
	return effective, true
}
