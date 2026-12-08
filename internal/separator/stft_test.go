package separator

import (
	"math"
	"testing"
)

func TestSTFTRoundTripStereoInterior(t *testing.T) {
	samples := 44100
	x := make([]float32, Channels*samples)
	for c := 0; c < Channels; c++ {
		for n := 0; n < samples; n++ {
			v := math.Sin(2*math.Pi*440*float64(n)/SampleRate) + 0.25*math.Sin(2*math.Pi*1717*float64(n)/SampleRate)
			x[c*samples+n] = float32(0.2 * v)
		}
	}
	plans := NewSpectralPlans()
	z, err := plans.Spec(x, Channels, samples)
	if err != nil {
		t.Fatal(err)
	}
	y, err := plans.ISpec(z, Channels, samples)
	if err != nil {
		t.Fatal(err)
	}
	maxErr := float64(0)
	var power, noise float64
	for c := 0; c < Channels; c++ {
		for n := EdgeInvalidSamples; n < samples-EdgeInvalidSamples; n++ {
			d := float64(y[c*samples+n] - x[c*samples+n])
			if math.Abs(d) > maxErr {
				maxErr = math.Abs(d)
			}
			power += float64(x[c*samples+n] * x[c*samples+n])
			noise += d * d
		}
	}
	if maxErr >= 1e-4 {
		t.Fatalf("interior max error %g >= 1e-4", maxErr)
	}
	if noise == 0 || 10*math.Log10(power/noise) < 80 {
		t.Fatalf("SNR too low: %f", 10*math.Log10(power/noise))
	}
}

func TestSpectralContractConstantsAndSilence(t *testing.T) {
	if ForwardFrames(343980) != 336 {
		t.Fatal(ForwardFrames(343980))
	}
	w := PeriodicHann()
	if w[0] != 0 || math.Abs(float64(w[NFFT/2]-1)) > 1e-6 {
		t.Fatal("not periodic Hann")
	}
	plans := NewSpectralPlans()
	length := 10240
	z, err := plans.Spec(make([]float32, Channels*length), Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	y, err := plans.ISpec(z, Channels, length)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range y {
		if v != 0 || math.IsNaN(float64(v)) {
			t.Fatalf("sample %d=%v", i, v)
		}
	}
}
