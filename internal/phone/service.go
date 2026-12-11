package phone

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
)

const defaultPort = 38475

type Options struct {
	CertPath   string
	Backend    Backend
	Translator *i18n.Translator
}

type Service struct {
	backend    Backend
	certPath   string
	translator *i18n.Translator

	mu      sync.Mutex
	running *runningPhoneServer
	hook    func(model.PhoneRemoteStatus)
}

type runningPhoneServer struct {
	server    *phoneServer
	http      *http.Server
	listeners []net.Listener
	addresses []net.IP
	port      int
	urls      []string
}

func NewService(options Options) *Service {
	return &Service{backend: options.Backend, certPath: options.CertPath, translator: options.Translator}
}

func NewBackend(library libraryBackend, player *audio.Engine, lyrics lyricsBackend, mic *audio.MicMonitor) Backend {
	return &appBackend{library: library, player: player, lyrics: lyrics, mic: mic}
}

func (s *Service) SetStateHook(hook func(model.PhoneRemoteStatus)) {
	s.mu.Lock()
	s.hook = hook
	s.mu.Unlock()
}

func (s *Service) Status() model.PhoneRemoteStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Service) statusLocked() model.PhoneRemoteStatus {
	if s.running == nil {
		return model.PhoneRemoteStatus{}
	}
	return model.PhoneRemoteStatus{
		Enabled:   true,
		URLs:      append([]string(nil), s.running.urls...),
		Clients:   s.running.server.clientCount(),
		MicActive: s.running.server.micConnected(),
	}
}

func (s *Service) notify() {
	s.mu.Lock()
	status := s.statusLocked()
	hook := s.hook
	s.mu.Unlock()
	if hook != nil {
		hook(status)
	}
}

func (s *Service) Start() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	if s.running != nil {
		status := s.statusLocked()
		s.mu.Unlock()
		return status, nil
	}
	s.mu.Unlock()

	addresses := lanAddresses()
	if len(addresses) == 0 {
		return model.PhoneRemoteStatus{}, errors.New("this computer is not on a local network")
	}
	if s.backend == nil {
		return model.PhoneRemoteStatus{}, errors.New("phone backend is unavailable")
	}
	certificate, err := loadOrCreateCertificate(s.certPath, addresses)
	if err != nil {
		return model.PhoneRemoteStatus{}, err
	}
	token, err := randomToken()
	if err != nil {
		return model.PhoneRemoteStatus{}, err
	}
	language := func() string { return "en" }
	if s.translator != nil {
		language = s.translator.Locale
	}
	server := newPhoneServer(s.backend, token, language, s.notify)
	listeners, err := bindListeners(addresses)
	if err != nil {
		return model.PhoneRemoteStatus{}, err
	}
	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
	}
	httpServer := &http.Server{
		Handler:           server,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	port := listenersPort(listeners)
	running := &runningPhoneServer{server: server, http: httpServer, listeners: listeners, addresses: append([]net.IP(nil), addresses...), port: port}
	for _, listener := range listeners {
		secured := tls.NewListener(listener, tlsConfig)
		go func() {
			if err := httpServer.Serve(secured); err != nil && !errors.Is(err, http.ErrServerClosed) {
				server.close()
			}
		}()
	}
	running.urls = phoneURLs(addresses, port, server.token())

	s.mu.Lock()
	if s.running != nil {
		s.mu.Unlock()
		server.close()
		_ = httpServer.Close()
		for _, listener := range listeners {
			_ = listener.Close()
		}
		return s.Status(), nil
	}
	s.running = running
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, nil
}

func (s *Service) Stop() model.PhoneRemoteStatus {
	s.mu.Lock()
	running := s.running
	s.running = nil
	s.mu.Unlock()
	if running != nil {
		running.server.close()
		_ = running.http.Close()
		for _, listener := range running.listeners {
			_ = listener.Close()
		}
	}
	s.notify()
	return s.Status()
}

func (s *Service) Renew() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if running == nil {
		return s.Status(), nil
	}
	token, err := running.server.renewToken()
	if err != nil {
		return s.Status(), err
	}
	s.mu.Lock()
	if s.running == running {
		s.running.urls = phoneURLs(running.addresses, running.port, token)
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, nil
}

func (s *Service) Close() { s.Stop() }

func randomToken() (string, error) {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

func lanAddresses() []net.IP {
	seen := map[string]bool{}
	var addresses []net.IP
	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				ip := addressIP(addr)
				if ip == nil || ip.To4() == nil || (!ip.IsPrivate() && !ip.IsLinkLocalUnicast()) {
					continue
				}
				key := ip.String()
				if !seen[key] {
					seen[key] = true
					addresses = append(addresses, ip)
				}
			}
		}
	}
	if primary := defaultRouteIPv4(); primary != nil && seen[primary.String()] {
		for index, address := range addresses {
			if address.Equal(primary) {
				addresses[0], addresses[index] = addresses[index], addresses[0]
				break
			}
		}
	}
	return addresses
}

func addressIP(addr net.Addr) net.IP {
	switch value := addr.(type) {
	case *net.IPNet:
		return value.IP
	case *net.IPAddr:
		return value.IP
	}
	return nil
}

func defaultRouteIPv4() net.IP {
	conn, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return nil
	}
	defer conn.Close()
	if address, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return address.IP
	}
	return nil
}

func bindListeners(addresses []net.IP) ([]net.Listener, error) {
	bindAddresses := append([]net.IP{net.ParseIP("127.0.0.1")}, addresses...)
	if listeners, err := bindAll(bindAddresses, defaultPort); err == nil {
		return listeners, nil
	}
	for range 5 {
		first, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		port := first.Addr().(*net.TCPAddr).Port
		listeners := []net.Listener{first}
		failed := false
		for _, address := range addresses {
			listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", address.String(), port))
			if err != nil {
				failed = true
				break
			}
			listeners = append(listeners, listener)
		}
		if !failed {
			return listeners, nil
		}
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}
	return nil, errors.New("failed to open a network port")
}

func bindAll(addresses []net.IP, port int) ([]net.Listener, error) {
	listeners := make([]net.Listener, 0, len(addresses))
	for _, address := range addresses {
		listener, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", address.String(), port))
		if err != nil {
			for _, open := range listeners {
				_ = open.Close()
			}
			return nil, err
		}
		listeners = append(listeners, listener)
	}
	return listeners, nil
}

func listenersPort(listeners []net.Listener) int {
	if len(listeners) == 0 {
		return 0
	}
	return listeners[0].Addr().(*net.TCPAddr).Port
}

func phoneURLs(addresses []net.IP, port int, token string) []string {
	urls := make([]string, 0, len(addresses))
	for _, address := range addresses {
		urls = append(urls, fmt.Sprintf("https://%s:%d/#%s", address.String(), port, token))
	}
	return urls
}
