package airplay

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HLSServer serves the generated HLS tree to AirPlay receivers. It listens on
// all IPv4 interfaces because loopback URLs are unreachable from a TV or
// receiver; BaseURL still contains the selected publishable LAN address.
type HLSServer struct {
	rootDir  string
	baseURL  string
	listener net.Listener
	server   *http.Server
}

func BindHLSServer(rootDir string) (*HLSServer, error) {
	ip, err := DetectPublishIP()
	if err != nil {
		return nil, err
	}
	return BindHLSServerWithIP(rootDir, ip)
}

func BindHLSServerWithIP(rootDir string, publishIP net.IP) (*HLSServer, error) {
	if publishIP == nil {
		return nil, errors.New("airplay: nil publish IP")
	}
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, fmt.Errorf("create airplay root %s: %w", rootDir, err)
	}
	listener, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		return nil, fmt.Errorf("bind airplay HLS server: %w", err)
	}
	server := &HLSServer{
		rootDir:  filepath.Clean(rootDir),
		listener: listener,
		baseURL:  fmt.Sprintf("http://%s:%d", publishIP.String(), listener.Addr().(*net.TCPAddr).Port),
	}
	server.server = &http.Server{
		Handler:           http.HandlerFunc(server.serveHTTP),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := server.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			// The service keeps no hidden goroutine error channel: startup errors
			// are returned synchronously, and shutdown is intentional. A runtime
			// accept error simply leaves the route unavailable to the native side.
			_ = listener.Close()
		}
	}()
	return server, nil
}

func (s *HLSServer) BaseURL() string     { return s.baseURL }
func (s *HLSServer) RootDir() string     { return s.rootDir }
func (s *HLSServer) PlaylistURL() string { return s.baseURL + "/audience-video.m3u8" }

func (s *HLSServer) Close() error {
	if s.server == nil {
		return nil
	}
	return s.server.Close()
}

func sanitizeRequestPath(urlPath string) (string, bool) {
	trimmed := strings.TrimPrefix(urlPath, "/")
	if trimmed == "" {
		return "playlist.m3u8", true
	}
	if strings.Contains(trimmed, "\x00") {
		return "", false
	}
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return filepath.Join(parts...), true
}

func hlsContentType(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".m3u8":
		return "application/vnd.apple.mpegurl"
	case ".mp4":
		return "video/mp4"
	case ".m4s":
		return "video/iso.segment"
	default:
		return "application/octet-stream"
	}
}

func (s *HLSServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	relative, ok := sanitizeRequestPath(r.URL.Path)
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	path := filepath.Join(s.rootDir, relative)
	cleanRoot := filepath.Clean(s.rootDir)
	cleanPath := filepath.Clean(path)
	if cleanPath != cleanRoot && !strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator)) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	file, err := os.Open(cleanPath)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || stat.IsDir() {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", hlsContentType(cleanPath))
	w.Header().Set("Accept-Ranges", "bytes")
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), file)
}

// DetectPublishIP chooses a non-loopback IPv4 address, preferring ordinary
// Ethernet/Wi-Fi interfaces over tunnels and virtual bridges.
func DetectPublishIP() (net.IP, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("enumerate network interfaces: %w", err)
	}
	type candidate struct {
		rank int
		ip   net.IP
	}
	var best *candidate
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 ||
			iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagPointToPoint != 0 ||
			isVirtualInterface(iface.Name) {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			ip := ipv4Of(address)
			if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
				continue
			}
			rank := interfaceRank(iface.Name)
			if best == nil || rank < best.rank {
				copy := append(net.IP(nil), ip...)
				best = &candidate{rank: rank, ip: copy}
			}
		}
	}
	if best == nil {
		return nil, errors.New("airplay: no non-loopback IPv4 address found")
	}
	return best.ip, nil
}

func ipv4Of(address net.Addr) net.IP {
	var ip net.IP
	switch value := address.(type) {
	case *net.IPNet:
		ip = value.IP
	case *net.IPAddr:
		ip = value.IP
	default:
		return nil
	}
	return ip.To4()
}

func interfaceRank(name string) int {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, "en0") || strings.HasPrefix(lower, "wlan") || strings.HasPrefix(lower, "wifi") || strings.HasPrefix(lower, "wl") {
		return 0
	}
	if strings.HasPrefix(lower, "en") || strings.HasPrefix(lower, "eth") {
		return 1
	}
	return 2
}

func isVirtualInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range []string{"lo", "utun", "awdl", "llw", "bridge", "ap", "p2p", "gif", "stf", "anpi", "vnic", "vmnet", "vboxnet", "docker", "tailscale", "tap", "tun", "wg"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
