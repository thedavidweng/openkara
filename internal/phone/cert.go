package phone

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const certRenewBefore = 30 * 24 * time.Hour

type storedCertificate struct {
	Addresses []string  `json:"addresses"`
	NotAfter  time.Time `json:"not_after"`
	CertPEM   string    `json:"cert_pem"`
	KeyPEM    string    `json:"key_pem"`
}

func loadOrCreateCertificate(path string, addresses []net.IP) (tls.Certificate, error) {
	if stored, err := readStoredCertificate(path); err == nil && certificateUsable(stored, addresses) {
		if cert, err := tls.X509KeyPair([]byte(stored.CertPEM), []byte(stored.KeyPEM)); err == nil {
			return cert, nil
		}
	}
	cert, stored, err := generateCertificate(addresses)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := writeStoredCertificate(path, stored); err != nil {
		return tls.Certificate{}, err
	}
	return cert, nil
}

func certificateUsable(stored storedCertificate, addresses []net.IP) bool {
	if time.Until(stored.NotAfter) < certRenewBefore {
		return false
	}
	known := map[string]bool{}
	for _, address := range stored.Addresses {
		known[address] = true
	}
	for _, address := range addresses {
		if !known[address.String()] {
			return false
		}
	}
	return true
}

func readStoredCertificate(path string) (storedCertificate, error) {
	var stored storedCertificate
	data, err := os.ReadFile(path)
	if err != nil {
		return stored, err
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return stored, err
	}
	if stored.CertPEM == "" || stored.KeyPEM == "" {
		return stored, errors.New("stored certificate is incomplete")
	}
	return stored, nil
}

func writeStoredCertificate(path string, stored storedCertificate) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func generateCertificate(addresses []net.IP) (tls.Certificate, storedCertificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, storedCertificate{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, storedCertificate{}, err
	}
	now := time.Now().UTC()
	ips := []net.IP{net.ParseIP("127.0.0.1")}
	ips = append(ips, addresses...)
	template := x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "OpenKara Phone Remote"},
		NotBefore:    now.Add(-24 * time.Hour),
		NotAfter:     now.Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, storedCertificate{}, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, storedCertificate{}, err
	}
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
	cert, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return tls.Certificate{}, storedCertificate{}, err
	}
	stored := storedCertificate{
		Addresses: make([]string, 0, len(addresses)),
		NotAfter:  template.NotAfter,
		CertPEM:   certPEM,
		KeyPEM:    keyPEM,
	}
	for _, address := range addresses {
		stored.Addresses = append(stored.Addresses, address.String())
	}
	return cert, stored, nil
}
