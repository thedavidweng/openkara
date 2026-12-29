//go:build !js

package apple

import (
	"errors"

	amcore "github.com/SyngUp/amcore-hiro-go"
)

// Login error kinds the UI translates. Keeping the amcore error mapping here
// leaves the upstream dependency out of the browser bundle.
const (
	LoginErrorAuthentication = "authentication_failed"
	LoginErrorInvalidCode    = "invalid_code"
	LoginErrorDeviceLimit    = "device_limit"
	LoginErrorAccountExists  = "account_exists"
	LoginErrorOther          = "other"
)

// ClassifyLoginError maps a login failure to a stable UI error kind.
func ClassifyLoginError(err error) string {
	switch {
	case errors.Is(err, amcore.ErrAuthenticationFailed):
		return LoginErrorAuthentication
	case errors.Is(err, amcore.ErrInvalidTwoStepCode), errors.Is(err, amcore.ErrTwoFactorCodeRejected):
		return LoginErrorInvalidCode
	case errors.Is(err, amcore.ErrDeviceLimitReached):
		return LoginErrorDeviceLimit
	case errors.Is(err, amcore.ErrAccountExists), errors.Is(err, amcore.ErrAlreadyLoggedIn):
		return LoginErrorAccountExists
	default:
		return LoginErrorOther
	}
}
