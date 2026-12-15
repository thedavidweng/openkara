//go:build !js

package sourcehost

import "net"

func lookupIP(host string) ([]net.IP, error) { return net.LookupIP(host) }
