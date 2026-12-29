//go:build js

package apple

// Login error kinds, mirroring the native build.
const (
	LoginErrorAuthentication = "authentication_failed"
	LoginErrorInvalidCode    = "invalid_code"
	LoginErrorDeviceLimit    = "device_limit"
	LoginErrorAccountExists  = "account_exists"
	LoginErrorOther          = "other"
)

// ClassifyLoginError always reports a generic failure in the browser build.
func ClassifyLoginError(error) string { return LoginErrorOther }
