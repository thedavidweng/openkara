package sourcehost

import "net"

// lookupIP cannot resolve names in the browser: requests go through fetch,
// so the browser resolves and connects, and its network policy guards the
// rest. Names that stay on this machine or network by definition are still
// classified, so the private-address check refuses them.
func lookupIP(host string) ([]net.IP, error) {
	if ip := localNameIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	return nil, nil
}
