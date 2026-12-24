package phone

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/thedavidweng/openkara/internal/audio"
	"github.com/thedavidweng/openkara/internal/config"
	"github.com/thedavidweng/openkara/internal/i18n"
	"github.com/thedavidweng/openkara/internal/model"
)

var defaultPort = 38475

var (
	errClosed = errors.New("phone remote is closed")
	errNoLAN  = errors.New("this computer is not on a local network")
)

type Options struct {
	Config     *config.Manager
	CertPath   string
	Backend    Backend
	Translator *i18n.Translator
	// What phones need to request online songs and to separate before queueing.
	Catalog   onlineCatalog
	Sources   sourceLister
	Separator requestSeparator
}

type Service struct {
	config       *config.Manager
	backend      Backend
	certPath     string
	translator   *i18n.Translator
	catalog      onlineCatalog
	sources      sourceLister
	requests     *requestQueue
	separating   atomic.Bool
	lanAddresses func() []net.IP
	lanPoll      time.Duration

	mu           sync.Mutex
	running      *runningPhoneServer
	guestVisible bool
	policy       guestPolicy
	guestToken   string
	trustedToken string
	hook         func(model.PhoneRemoteStatus)
	watcherStop  chan struct{}
	watcherDone  chan struct{}
	closed       bool
}

type runningPhoneServer struct {
	server      *phoneServer
	http        *http.Server
	listeners   []*phoneListener
	addresses   []net.IP
	port        int
	urls        []string
	guestURL    string
	tlsConfig   *tls.Config
	certificate *atomic.Pointer[tls.Certificate]
}

type phoneListener struct {
	listener      net.Listener
	address       net.IP
	closeExpected atomic.Bool
}

func NewService(options Options) *Service {
	s := &Service{
		backend:      options.Backend,
		certPath:     options.CertPath,
		translator:   options.Translator,
		lanAddresses: lanAddresses,
		lanPoll:      3 * time.Second,
		config:       options.Config,
		catalog:      options.Catalog,
		sources:      options.Sources,
	}
	s.separating.Store(true)
	s.policy = guestPolicy{sources: []string{model.GuestSourceLibrary}, mic: model.GuestMicrophoneAsk}
	if s.config != nil {
		cfg := s.config.Config()
		s.policy = guestPolicy{full: cfg.GuestFullControl, sources: cfg.EffectiveGuestSources(), mic: cfg.EffectiveGuestMicrophone()}
		s.guestVisible = cfg.GuestQRVisible
		s.separating.Store(cfg.EffectivePhoneSeparateRequests())
	}
	s.requests = newRequestQueue(options.Backend, options.Catalog, options.Separator, func() bool {
		return options.Separator != nil && s.separating.Load()
	})
	return s
}

func NewBackend(library libraryBackend, player *audio.Engine, lyrics lyricsBackend, mic *audio.MicMonitor, engine romanizer) Backend {
	return &appBackend{library: library, player: player, lyrics: lyrics, mic: mic, romans: pronunciations{engine: engine}}
}

// SetStateHook delivers the current status at once, since RestoreGuestQR can
// open a session before the UI subscribes.
func (s *Service) SetStateHook(hook func(model.PhoneRemoteStatus)) {
	s.mu.Lock()
	s.hook = hook
	s.mu.Unlock()
	s.notify()
}

func (s *Service) Status() model.PhoneRemoteStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Service) statusLocked() model.PhoneRemoteStatus {
	status := model.PhoneRemoteStatus{
		Enabled:          s.trustedToken != "",
		GuestVisible:     s.guestVisible,
		GuestFullControl: s.policy.full,
		GuestSources:     s.policy.sources,
		GuestMicrophone:  s.policy.mic,
		SeparateRequests: s.separating.Load(),
	}
	if r := s.running; r != nil {
		status.GuestActive = s.guestToken != "" && r.server.token(&r.server.guest) != ""
		if status.GuestActive && s.guestVisible {
			status.GuestURL = r.guestURL
			if r.guestURL != "" {
				status.GuestCode = r.server.guestCode()
			}
		}
		status.URLs = append([]string(nil), r.urls...)
		status.Clients = r.server.clientCount()
		status.MicActive = r.server.micConnected()
		status.MicRequests = r.server.pendingMicRequests()
	}
	status.GuestUnavailable = s.guestVisible && (s.running == nil || len(s.running.addresses) == 0)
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
	return s.updateGuests(func(p *guestPolicy) { p.full = full })
}

// SetGuestSource opens or closes one place guests may request songs from: the
// library, YouTube links, or an online source.
func (s *Service) SetGuestSource(id string, allowed bool) error {
	return s.updateGuests(func(p *guestPolicy) {
		// A new slice: guest snapshots still hold the old one.
		p.sources = slices.DeleteFunc(slices.Clone(p.sources), func(source string) bool { return source == id })
		if allowed {
			p.sources = append(p.sources, id)
		}
	})
}

func (s *Service) SetGuestMicrophone(mode model.GuestMicrophone) error {
	return s.updateGuests(func(p *guestPolicy) { p.mic = mode })
}

func (s *Service) updateGuests(change func(*guestPolicy)) error {
	s.mu.Lock()
	change(&s.policy)
	policy := s.policy
	if s.running != nil {
		s.running.server.setGuestPolicy(policy)
	}
	// A failed preference save must not undo a live downgrade.
	var err error
	if s.config != nil {
		err = s.config.Update(func(cfg *config.AppConfig) {
			cfg.GuestFullControl, cfg.GuestSources, cfg.GuestMicrophone = policy.full, &policy.sources, &policy.mic
		})
	}
	s.mu.Unlock()
	s.notify()
	return err
}

// AnswerGuestMic answers a guest waiting for the microphone. The answer holds
// until the guest session ends.
func (s *Service) AnswerGuestMic(id string, allow bool) {
	s.mu.Lock()
	if s.running != nil {
		s.running.server.answerMicRequest(id, allow)
	}
	s.mu.Unlock()
	s.notify()
}

// SetSeparateRequests chooses whether requested songs are separated before they
// queue. Turning it off queues the songs that are waiting for that.
func (s *Service) SetSeparateRequests(separate bool) error {
	s.separating.Store(separate)
	var err error
	if s.config != nil {
		err = s.config.Update(func(cfg *config.AppConfig) { cfg.PhoneSeparateRequests = &separate })
	}
	if !separate {
		// Off the UI thread: queueing notifies the UI and waits for it.
		s.requests.wg.Go(s.requests.release)
	}
	s.notify()
	return err
}

// ImportProgress forwards the catalog's import events, so phones see how far
// their downloads are.
func (s *Service) ImportProgress(ev model.StreamingImportEvent) { s.requests.importProgress(ev) }

// ShowGuestQR makes a guest link available without enabling Settings pairing.
func (s *Service) ShowGuestQR() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	var saveErr error
	if !s.closed {
		saveErr = s.setGuestVisibleLocked(true)
	}
	startErr := s.startLocked(true)
	s.ensureWatcherLocked()
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, errors.Join(saveErr, startErr)
}

// HideGuestQR removes the stage badge without revoking paired guests.
func (s *Service) HideGuestQR() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	err := s.setGuestVisibleLocked(false)
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

// EndGuestSession revokes every guest credential while leaving the trusted
// pairing and its microphone socket alone.
func (s *Service) EndGuestSession() (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	err := s.setGuestVisibleLocked(false)
	s.guestToken = ""
	if s.running != nil {
		s.syncPairingTokensLocked()
		s.refreshURLsLocked()
		if s.trustedToken == "" {
			s.closeLocked()
		}
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

// RestoreGuestQR reopens a guest session for the persisted stage preference.
// Credentials are deliberately memory-only, so a restored session gets a fresh
// token on every application start.
func (s *Service) RestoreGuestQR() (model.PhoneRemoteStatus, error) {
	if s.config == nil || !s.config.Config().GuestQRVisible {
		return s.Status(), nil
	}
	return s.ShowGuestQR()
}

func (s *Service) setGuestVisibleLocked(visible bool) error {
	s.guestVisible = visible
	if s.config == nil {
		return nil
	}
	return s.config.Update(func(cfg *config.AppConfig) { cfg.GuestQRVisible = visible })
}

func (s *Service) start(guest bool) (model.PhoneRemoteStatus, error) {
	s.mu.Lock()
	err := s.startLocked(guest)
	s.ensureWatcherLocked()
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

func (s *Service) startLocked(guest bool) error {
	if s.closed {
		return errClosed
	}
	hadTrusted := s.trustedToken != ""
	if guest && s.guestToken == "" {
		token, err := randomToken()
		if err != nil {
			return err
		}
		s.guestToken = token
	}
	if !guest && s.trustedToken == "" {
		token, err := randomToken()
		if err != nil {
			return err
		}
		s.trustedToken = token
	}
	var err error
	if s.running == nil {
		err = s.listenLocked()
	}
	if err == nil {
		s.syncPairingTokensLocked()
		s.refreshURLsLocked()
		if len(s.running.addresses) == 0 {
			err = errNoLAN
		}
	}
	if err != nil && !guest && !hadTrusted {
		// Starting trusted pairing offline still reports an error, as before;
		// only an already-enabled pairing survives a later network loss.
		s.trustedToken = ""
		s.syncPairingTokensLocked()
		s.refreshURLsLocked()
		if s.guestToken == "" {
			s.closeLocked()
		}
	}
	return err
}

func (s *Service) syncPairingTokensLocked() {
	if s.running == nil {
		return
	}
	server := s.running.server
	if server.token(&server.trusted) != s.trustedToken {
		server.setToken(&server.trusted, s.trustedToken)
	}
	if server.token(&server.guest) != s.guestToken {
		server.setToken(&server.guest, s.guestToken)
	}
}

func (s *Service) refreshURLsLocked() {
	r := s.running
	if r == nil {
		return
	}
	r.urls = nil
	r.guestURL = ""
	if len(r.addresses) == 0 {
		return
	}
	if s.trustedToken != "" {
		r.urls = phoneURLs(r.addresses, r.port, s.trustedToken)
	}
	if s.guestToken != "" {
		r.guestURL = fmt.Sprintf("http://%s:%d%s#%s", r.addresses[0], r.port, guestPath, s.guestToken)
	}
}

func (s *Service) listenLocked() error {
	if s.backend == nil {
		return errors.New("phone backend is unavailable")
	}
	desired := uniqueIPs(s.lanAddresses())
	listeners, err := openListeners(desired)
	if err != nil {
		return err
	}
	bound := boundLANAddresses(listeners, desired)
	certificate, err := loadOrCreateCertificate(s.certPath, certificateAddresses(bound))
	if err != nil {
		for _, listener := range listeners {
			_ = listener.listener.Close()
		}
		return err
	}
	language := func() string { return "en" }
	if s.translator != nil {
		language = s.translator.Locale
	}
	server := newPhoneServer(s.backend, "", language, s.notify)
	server.policy = s.policy
	if s.config != nil {
		server.youTube = func() bool { cfg := s.config.Config(); return cfg.EffectiveYoutubeSourceEnabled() }
	}
	server.requests, server.catalog, server.sources = s.requests, s.catalog, s.sources
	certificates := &atomic.Pointer[tls.Certificate]{}
	certificates.Store(&certificate)
	tlsConfig := &tls.Config{
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return certificates.Load(), nil
		},
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
	}
	httpServer := &http.Server{
		Handler:           server,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	port := listeners[0].listener.Addr().(*net.TCPAddr).Port
	running := &runningPhoneServer{
		server:      server,
		http:        httpServer,
		listeners:   listeners,
		addresses:   bound,
		port:        port,
		tlsConfig:   tlsConfig,
		certificate: certificates,
	}
	for _, listener := range listeners {
		running.serve(listener)
	}
	s.running = running
	return nil
}

func (r *runningPhoneServer) serve(listener *phoneListener) {
	mixed := newSniffingListener(listener.listener, r.tlsConfig)
	go func() {
		if err := r.http.Serve(mixed); err != nil && !errors.Is(err, http.ErrServerClosed) && !listener.closeExpected.Load() {
			r.server.close()
		}
	}()
}

// Stop disables the trusted Settings remote. The shared listener remains up
// while guests are using it, even when no trusted phones are connected.
func (s *Service) Stop() model.PhoneRemoteStatus {
	s.mu.Lock()
	s.trustedToken = ""
	if s.running != nil {
		if s.guestToken == "" {
			s.closeLocked()
		} else {
			s.syncPairingTokensLocked()
			s.refreshURLsLocked()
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
	if s.trustedToken != "" {
		var token string
		if token, err = randomToken(); err == nil {
			s.trustedToken = token
			s.syncPairingTokensLocked()
			s.refreshURLsLocked()
		}
	}
	status := s.statusLocked()
	s.mu.Unlock()
	s.notify()
	return status, err
}

func (s *Service) closeLocked() {
	if r := s.running; r != nil {
		for _, listener := range r.listeners {
			listener.closeExpected.Store(true)
		}
		r.server.close()
		_ = r.http.Close()
		for _, listener := range r.listeners {
			_ = listener.listener.Close()
		}
		s.running = nil
	}
}

func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.requests.close()
	s.closeLocked()
	s.trustedToken = ""
	s.guestToken = ""
	stop := s.watcherStop
	done := s.watcherDone
	s.watcherStop = nil
	s.watcherDone = nil
	if stop != nil {
		close(stop)
	}
	s.mu.Unlock()
	if done != nil {
		<-done
	}
	s.notify()
}

func (s *Service) ensureWatcherLocked() {
	if s.closed || s.watcherDone != nil || s.running == nil && !s.guestVisible {
		return
	}
	interval := s.lanPoll
	if interval <= 0 {
		interval = 3 * time.Second
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	s.watcherStop = stop
	s.watcherDone = done
	go s.watchLAN(stop, done, interval)
}

func (s *Service) watchLAN(stop <-chan struct{}, done chan<- struct{}, interval time.Duration) {
	defer close(done)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		changed := s.reconcileLANLocked()
		s.mu.Unlock()
		if changed {
			s.notify()
		}
	}
}

func (s *Service) reconcileLANLocked() bool {
	desired := uniqueIPs(s.lanAddresses())
	if s.running == nil {
		if !s.guestVisible || len(desired) == 0 {
			return false
		}
		if err := s.listenLocked(); err != nil {
			return false
		}
		s.syncPairingTokensLocked()
		s.refreshURLsLocked()
		return true
	}

	r := s.running
	oldAddresses := copyIPs(r.addresses)
	oldURLs := slices.Clone(r.urls)
	oldGuestURL := r.guestURL
	listeners := r.listeners[:0]
	for _, listener := range r.listeners {
		if listener.address != nil && !containsIP(desired, listener.address) {
			closePhoneListener(listener)
			continue
		}
		listeners = append(listeners, listener)
	}
	r.listeners = listeners
	// Certify a new address before binding it: a bound socket completes TCP
	// handshakes even before it is served, so it must never exist uncertified.
	var pending []net.IP
	for _, address := range desired {
		if !sharesLoopbackListener(address) && !hasLANListener(r.listeners, address) {
			pending = append(pending, address)
		}
	}
	if len(pending) > 0 {
		wanted := append(boundLANAddresses(r.listeners, desired), pending...)
		if certificate, err := loadOrCreateCertificate(s.certPath, certificateAddresses(wanted)); err == nil {
			r.certificate.Store(&certificate)
		} else {
			current := r.certificate.Load()
			pending = slices.DeleteFunc(pending, func(address net.IP) bool { return !certificateCovers(current, address) })
		}
	}
	for _, address := range pending {
		raw, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", address.String(), r.port))
		if err != nil {
			continue
		}
		listener := &phoneListener{listener: raw, address: copyIP(address)}
		r.listeners = append(r.listeners, listener)
		r.serve(listener)
	}
	r.addresses = boundLANAddresses(r.listeners, desired)
	s.refreshURLsLocked()
	changed := !sameIPs(oldAddresses, r.addresses)
	return changed || !slices.Equal(oldURLs, r.urls) || oldGuestURL != r.guestURL
}

func certificateCovers(certificate *tls.Certificate, address net.IP) bool {
	if certificate == nil || certificate.Leaf == nil {
		return false
	}
	for _, covered := range certificate.Leaf.IPAddresses {
		if covered.Equal(address) {
			return true
		}
	}
	return false
}

func removePhoneListener(listeners []*phoneListener, target *phoneListener) []*phoneListener {
	for index, listener := range listeners {
		if listener == target {
			return append(listeners[:index], listeners[index+1:]...)
		}
	}
	return listeners
}

func closePhoneListener(listener *phoneListener) {
	listener.closeExpected.Store(true)
	_ = listener.listener.Close()
}

func openListeners(addresses []net.IP) ([]*phoneListener, error) {
	listeners, missing, err := bindListeners(defaultPort, addresses)
	if err == nil && !missing {
		return listeners, nil
	}
	closeListeners(listeners)
	for attempt := 0; ; attempt++ {
		listeners, missing, err = bindListeners(0, addresses)
		if err != nil {
			if attempt == 4 {
				return nil, err
			}
			continue
		}
		if !missing {
			return listeners, nil
		}
		if attempt == 4 {
			return listeners, nil
		}
		closeListeners(listeners)
	}
}

func bindListeners(port int, addresses []net.IP) ([]*phoneListener, bool, error) {
	loopback, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, false, err
	}
	port = loopback.Addr().(*net.TCPAddr).Port
	listeners := []*phoneListener{{listener: loopback}}
	missing := false
	for _, address := range addresses {
		if sharesLoopbackListener(address) {
			continue
		}
		raw, err := net.Listen("tcp4", fmt.Sprintf("%s:%d", address.String(), port))
		if err != nil {
			missing = true
			continue
		}
		listeners = append(listeners, &phoneListener{listener: raw, address: copyIP(address)})
	}
	return listeners, missing, nil
}

func closeListeners(listeners []*phoneListener) {
	for _, listener := range listeners {
		_ = listener.listener.Close()
	}
}

func sharesLoopbackListener(address net.IP) bool {
	return address.Equal(net.IPv4(127, 0, 0, 1))
}

func boundLANAddresses(listeners []*phoneListener, desired []net.IP) []net.IP {
	bound := make([]net.IP, 0, len(desired))
	for _, address := range desired {
		if sharesLoopbackListener(address) || hasLANListener(listeners, address) {
			bound = append(bound, copyIP(address))
		}
	}
	return bound
}

func hasLANListener(listeners []*phoneListener, address net.IP) bool {
	for _, listener := range listeners {
		if listener.address != nil && listener.address.Equal(address) {
			return true
		}
	}
	return false
}

func certificateAddresses(addresses []net.IP) []net.IP {
	out := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		if !sharesLoopbackListener(address) {
			out = append(out, copyIP(address))
		}
	}
	return out
}

func uniqueIPs(addresses []net.IP) []net.IP {
	seen := map[string]bool{}
	out := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		if address == nil || seen[address.String()] {
			continue
		}
		seen[address.String()] = true
		out = append(out, copyIP(address))
	}
	return out
}

func copyIP(address net.IP) net.IP {
	return append(net.IP(nil), address...)
}

func copyIPs(addresses []net.IP) []net.IP {
	out := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		out = append(out, copyIP(address))
	}
	return out
}

func containsIP(addresses []net.IP, needle net.IP) bool {
	for _, address := range addresses {
		if address.Equal(needle) {
			return true
		}
	}
	return false
}

func sameIPs(first, second []net.IP) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if !first[index].Equal(second[index]) {
			return false
		}
	}
	return true
}

func randomToken() (string, error) {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

// randomCode returns a guest pairing code drawn uniformly from 0000 to 9999.
func randomCode() string {
	var data [2]byte
	for {
		_, _ = rand.Read(data[:]) // crypto/rand.Read never fails.
		// 60000 is the largest multiple of 10000 that fits, so every code is equally likely.
		if value := binary.BigEndian.Uint16(data[:]); value < 60000 {
			return fmt.Sprintf("%04d", value%10000)
		}
	}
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

func phoneURLs(addresses []net.IP, port int, token string) []string {
	urls := make([]string, 0, len(addresses))
	for _, address := range addresses {
		urls = append(urls, fmt.Sprintf("https://%s:%d/#%s", address.String(), port, token))
	}
	return urls
}
