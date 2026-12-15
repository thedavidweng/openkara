package sourcehost

import "net"

// lookupIP finds nothing in the browser: Go cannot resolve names there, and
// requests go through fetch, so the browser resolves and connects.
func lookupIP(string) ([]net.IP, error) { return nil, nil }
