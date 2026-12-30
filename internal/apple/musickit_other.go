//go:build !darwin && !js

package apple

type unsupportedMusicKitBridge struct{}

func defaultMusicKitBridge() MusicKitBridge { return unsupportedMusicKitBridge{} }

func (unsupportedMusicKitBridge) Available() bool        { return false }
func (unsupportedMusicKitBridge) Status() MusicKitStatus { return MusicKitUnsupported }
func (unsupportedMusicKitBridge) Authorize(bool) (*MusicKitSession, error) {
	return nil, ErrUnsupported
}
func (unsupportedMusicKitBridge) Refresh(bool) (*MusicKitSession, error) {
	return nil, ErrUnsupported
}
