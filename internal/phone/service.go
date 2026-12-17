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
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
)

const defaultPort = 38475

type Options struct {
	Config     *config.Manager
	CertPath   string
	Backend    Backend
	Translator *i18n.Translator
}

type Service struct {
	config       *config.Manager
	backend      Backend
	certPath     string
	translator   *i18n.Translator
	lanAddresses func() []net.IP

	mu               sync.Mutex
	running          *runningPhoneServer
	guestUnavailable bool
	guestFullControl bool
	hook             func(model.PhoneRemoteStatus)
}

type runningPhoneServer struct {
	server    *phoneServer
	http      *http.Server
	listeners []net.Listener
	addresses []net.IP
	port      int
	urls      []string
	guestURL  string
}

func NewService(options Options) *Service {
	s := &Service{backend: options.Backend, certPath: options.CertPath, translator: options.Translator, lanAddresses: lanAddresses, config: options.Config}
	if s.config != nil {
		s.guestFullControl = s.config.Config().GuestFullControl
	}
	return s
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
	status := model.PhoneRemoteStatus{
		GuestUnavailable: s.guestUnavailable,
		GuestFullControl: s.guestFullControl,
	}
	if r := s.running; r != nil {
		status.Enabled = len(r.urls) != 0
		status.GuestURL = r.guestURL
		status.URLs = append([]string(nil), r.urls...)
		status.Clients = r.server.clientCount()
		status.MicActive = r.server.micConnected()
	}
	return status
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
	return s.start(false)
}

// SetGuestFullControl updates every paired guest without rotating credentials.
func (s *Service) SetGuestFullControl(full bool) error {
	s.mu.Lock()
	s.guestFullControl = full
	if s.running != nil {
		s.running.server.setGuestFullControl(full)
	}
	// A failed preference save must not undo a live downgrade.
	var err error
	if s.config != nil {
		err = s.config.Update(func(cfg *config.AppConfig) { cfg.GuestFullControl = full })
	}
	s.mu.Unlock()
	s.notify()
	return err
}

// ShowGuestQR makes a guest link available without enabling Settings pairing.
func (s *Service) ShowGuestQR() (model.PhoneRemoteStatus, error) {
	return s.start(true)
}

func (s *Service) start(guest bool) (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	err := s.startLocked(guest)
	if guest {
		s.guestUnavailable = err != nil
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

func (s *Service) startLocked(guest bool) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	if s.running == nil {
		if err := s.listenLocked(); err != nil {
			return err
		}
	}
	r := s.running
	if guest && r.guestURL == "" {
		r.server.setToken(&r.server.guest, token)
		r.guestURL = fmt.Sprintf("https://%s:%d%s#%s", r.addresses[0], r.port, guestPath, token)
	} else if !guest && len(r.urls) == 0 {
		r.server.setToken(&r.server.trusted, token)
		r.urls = phoneURLs(r.addresses, r.port, token)
	}
	return nil
}

func (s *Service) listenLocked() error {
	addresses := s.lanAddresses()
	if len(addresses) == 0 {
		return errors.New("this computer is not on a local network")
	}
	if s.backend == nil {
		return errors.New("phone backend is unavailable")
	}
	certificate, err := loadOrCreateCertificate(s.certPath, addresses)
	if err != nil {
		return err
	}
	language := func() string { return "en" }
	if s.translator != nil {
		language = s.translator.Locale
	}
	server := newPhoneServer(s.backend, "", language, s.notify)
	server.guestFullControl = s.guestFullControl
	listeners, err := bindListeners(addresses)
	if err != nil {
		return err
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
	s.running = running
	return nil
}

// Stop disables the trusted Settings remote. The shared listener remains up
// while guests are using it, even when no trusted phones are connected.
func (s *Service) Stop() model.PhoneRemoteStatus {
	s.mu.Lock()
	if r := s.running; r != nil {
		if r.guestURL == "" {
			s.closeLocked()
		} else {
			r.server.setToken(&r.server.trusted, "")
			r.urls = nil
		}
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status
}

func (s *Service) Renew() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	var err error
	if r := s.running; r != nil && len(r.urls) != 0 {
		var token string
		if token, err = randomToken(); err == nil {
			r.server.setToken(&r.server.trusted, token)
			r.urls = phoneURLs(r.addresses, r.port, token)
		}
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

func (s *Service) closeLocked() {
	if r := s.running; r != nil {
		r.server.close()
		_ = r.http.Close()
		for _, listener := range r.listeners {
			_ = listener.Close()
		}
		s.running = nil
	}
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closeLocked()
	s.mu.Unlock()
	s.notify()
}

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
	loopback := net.ParseIP("127.0.0.1")
	bindAddresses := []net.IP{loopback}
	for _, address := range addresses {
		if !address.Equal(loopback) {
			bindAddresses = append(bindAddresses, address)
		}
	}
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
		for _, address := range bindAddresses[1:] {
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
