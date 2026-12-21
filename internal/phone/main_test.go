package phone

import (
	"os"
	"testing"
)

// Other test packages run in parallel processes and may start a phone service
// on the default port, so this package's servers take ephemeral ports.
func TestMain(m *testing.M) {
	defaultPort = 0
	os.Exit(m.Run())
}
