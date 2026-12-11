package phone

import (
	"crypto/x509"
	"net"
	"path/filepath"
	"testing"
)

func TestCertificatePersistsAndCoversLANAddresses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "phone-remote", "certificate.json")
	addresses := []net.IP{net.ParseIP("192.168.1.20")}
	first, err := loadOrCreateCertificate(path, addresses)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(first.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ip := range cert.IPAddresses {
		found = found || ip.Equal(addresses[0])
	}
	if !found {
		t.Fatalf("certificate SANs = %v", cert.IPAddresses)
	}
	second, err := loadOrCreateCertificate(path, addresses)
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Certificate[0]) != string(second.Certificate[0]) {
		t.Fatal("certificate was regenerated although the LAN address is unchanged")
	}
	third, err := loadOrCreateCertificate(path, []net.IP{net.ParseIP("192.168.1.21")})
	if err != nil {
		t.Fatal(err)
	}
	if string(first.Certificate[0]) == string(third.Certificate[0]) {
		t.Fatal("certificate was not regenerated for a new LAN address")
	}
}

func TestLANPeerFilter(t *testing.T) {
	for remote, want := range map[string]bool{
		"127.0.0.1:1234":   true,
		"192.168.1.8:1234": true,
		"10.0.0.8:1234":    true,
		"172.16.0.8:1234":  true,
		"169.254.1.8:1234": true,
		"8.8.8.8:1234":     false,
		"100.64.0.1:1234":  false,
		"[fd00::1]:1234":   true,
		"[fe80::1]:1234":   true,
		"unexpected":       false,
	} {
		if got := allowedPeer(remote); got != want {
			t.Errorf("allowedPeer(%q) = %v, want %v", remote, got, want)
		}
	}
}
