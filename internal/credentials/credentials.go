package credentials

import (
	"errors"
	"fmt"
	"strings"
)

var ErrNotFound = errors.New("credential not found")
var ErrUnavailable = errors.New("system credential store unavailable")

// Store is the small secret-storage boundary shared by remote-library and
// streaming-source integrations. service namespaces the application-owned
// secret; account identifies the remote account or source binding.
type Store interface {
	Get(service, account string) (string, error)
	Set(service, account, secret string) error
	Delete(service, account string) error
}

func Missing(service, account string) error {
	return fmt.Errorf("%w: %s:%s", ErrNotFound, service, account)
}

func commandError(err error, out []byte) error {
	if err == nil {
		return nil
	}
	return errors.Join(ErrUnavailable, err, errors.New(strings.TrimSpace(string(out))))
}
