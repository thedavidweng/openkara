//go:build !darwin

package separator

func accelerateAvailable() bool                               { return false }
func accelerateRunBatch(*spectralWorkspace, uintptr, uintptr) {}

func (p *SpectralPlans) specChannelAccelerate([]float32, []float32, int, int, int, *spectralWorkspace) bool {
	return false
}
func (p *SpectralPlans) ispecChannelAccelerate([]float32, []float32, int, int, int, int, []float32, *spectralWorkspace) bool {
	return false
}
