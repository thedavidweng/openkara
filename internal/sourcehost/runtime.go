package sourcehost

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
	"github.com/MoeForge/moejs/engine"
	"github.com/MoeForge/moejs/eventloop"
	"github.com/thedavidweng/openkara/internal/model"
)

type pluginRuntime struct {
	mu           sync.Mutex
	rt           *moejs.Runtime
	loop         *eventloop.Loop
	mod          *moejs.Module
	manifest     model.SourceManifest
	sourceID     string
	host         *Host
	client       *http.Client
	jar          http.CookieJar
	storage      map[string]string
	ownerBinding string
	callContext  context.Context
}

type pluginFetchRequest struct {
	URL          string            `json:"url"`
	Method       string            `json:"method"`
	Headers      map[string]string `json:"headers"`
	Body         any               `json:"body"`
	ResponseType string            `json:"responseType"`
	TimeoutMS    uint32            `json:"timeout_ms"`
}

type pluginFetchResponse struct {
	Status     int               `json:"status"`
	Headers    map[string]string `json:"headers"`
	Body       any               `json:"body"`
	URL        string            `json:"url"`
	SetCookies []string          `json:"setCookies"`
	rawBody    []byte
}

func (h *Host) runtimeLocked(sourceID string) (*pluginRuntime, error) {
	if p := h.runtimes[sourceID]; p != nil {
		return p, nil
	}
	stored, ok := h.state.Sources[sourceID]
	if !ok || stored.Active == nil {
		return nil, fmt.Errorf("source not installed: %s", sourceID)
	}
	if !stored.Enabled {
		return nil, fmt.Errorf("source disabled: %s", sourceID)
	}
	manifest := stored.Active.Manifest
	if _, err := os.Lstat(filepath.Join(stored.Active.PackageDir, ".verified-files.json")); err == nil {
		if err := verifyPackageSeal(stored.Active.PackageDir); err != nil {
			return nil, err
		}
	}
	entry, err := manifestEntryPath(stored.Active.PackageDir, manifest.Entry)
	if err != nil {
		return nil, err
	}
	source, err := os.ReadFile(entry)
	if err != nil {
		return nil, err
	}
	mod, err := moejs.Compile(manifest.Entry, string(source))
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	p := &pluginRuntime{manifest: manifest, sourceID: sourceID, host: h, mod: mod, jar: jar, storage: map[string]string{}, ownerBinding: stored.OwnerBinding}
	p.client = &http.Client{Jar: jar, Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		if len(via) > 0 && !sameOrigin(req.URL, via[len(via)-1].URL) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
		}
		if err := validatePluginURL(req.URL, h.loopback); err != nil {
			return err
		}
		return nil
	}}
	if err := p.loadStorage(); err != nil {
		return nil, err
	}
	p.rt = moejs.NewRuntime(moejs.Options{MemoryLimit: 64 << 20})
	if err := p.installGlobals(); err != nil {
		return nil, err
	}
	loop, err := eventloop.New(p.rt, eventloop.Options{})
	if err != nil {
		return nil, err
	}
	p.loop = loop
	if err := p.rt.Load(mod); err != nil {
		return nil, err
	}
	h.runtimes[sourceID] = p
	return p, nil
}

func sameOrigin(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

func privateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func validatePluginURL(u *url.URL, allowLoopback bool) error {
	if u.Scheme != "https" && u.Scheme != "http" {
		return errors.New("only HTTP(S) requests are allowed")
	}
	if u.Scheme == "http" && !allowLoopback {
		return errors.New("plain HTTP requests are not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("request URL has no host")
	}
	if ip := net.ParseIP(host); ip != nil {
		if privateIP(ip) && !(allowLoopback && ip.IsLoopback()) {
			return errors.New("private network addresses are not allowed")
		}
		return nil
	}
	addresses, err := net.LookupIP(host)
	if err != nil {
		return err
	}
	for _, ip := range addresses {
		if privateIP(ip) && !(allowLoopback && ip.IsLoopback()) {
			return errors.New("private network addresses are not allowed")
		}
	}
	return nil
}

func originAllowed(rawurl string, origins []string) bool {
	u, err := url.Parse(rawurl)
	if err != nil {
		return false
	}
	origin := u.Scheme + "://" + u.Host
	for _, allowed := range origins {
		if strings.TrimSuffix(allowed, "/") == origin {
			return true
		}
	}
	return false
}

func forbiddenHeader(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "host", "connection", "keep-alive", "proxy-authenticate", "proxy-authorization", "te", "trailer", "transfer-encoding", "upgrade":
		return true
	}
	return strings.HasPrefix(name, "sec-") || strings.HasPrefix(name, "proxy-")
}

func (p *pluginRuntime) performFetch(ctx context.Context, request pluginFetchRequest) (pluginFetchResponse, error) {
	if request.Method == "" {
		request.Method = http.MethodGet
	}
	method := strings.ToUpper(request.Method)
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
	default:
		return pluginFetchResponse{}, errors.New("unsupported request method")
	}
	u, err := url.Parse(request.URL)
	if err != nil {
		return pluginFetchResponse{}, err
	}
	if !originAllowed(request.URL, append(append([]string(nil), p.manifest.ResourceOrigins...), p.manifest.MediaOrigins...)) {
		return pluginFetchResponse{}, errors.New("request origin is not declared by the source")
	}
	if err := validatePluginURL(u, p.host.loopback); err != nil {
		return pluginFetchResponse{}, err
	}
	var body io.Reader
	if request.Body != nil {
		var data []byte
		switch value := request.Body.(type) {
		case string:
			data = []byte(value)
		case []byte:
			data = value
		default:
			encoded, _ := json.Marshal(value)
			data = encoded
		}
		if len(data) > 1<<20 {
			return pluginFetchResponse{}, errors.New("request body exceeds 1 MiB")
		}
		body = bytes.NewReader(data)
	}
	timeout := 10 * time.Second
	if request.TimeoutMS > 0 {
		timeout = time.Duration(request.TimeoutMS) * time.Millisecond
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, request.URL, body)
	if err != nil {
		return pluginFetchResponse{}, err
	}
	for name, value := range request.Headers {
		if forbiddenHeader(name) {
			return pluginFetchResponse{}, fmt.Errorf("forbidden request header %s", name)
		}
		req.Header.Set(name, value)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return pluginFetchResponse{}, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, (8<<20)+1))
	if err != nil {
		return pluginFetchResponse{}, err
	}
	if len(data) > 8<<20 {
		return pluginFetchResponse{}, errors.New("response body exceeds 8 MiB")
	}
	headers := map[string]string{}
	setCookies := append([]string(nil), res.Header.Values("Set-Cookie")...)
	for name, values := range res.Header {
		if strings.EqualFold(name, "set-cookie") {
			continue
		}
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	var decoded any = string(data)
	switch strings.ToLower(request.ResponseType) {
	case "", "text":
		decoded = string(data)
	case "json":
		if len(data) == 0 {
			decoded = nil
		} else if err := json.Unmarshal(data, &decoded); err != nil {
			return pluginFetchResponse{}, err
		}
	case "bytes":
		decoded = nil
	}
	return pluginFetchResponse{Status: res.StatusCode, Headers: headers, Body: decoded, URL: res.Request.URL.String(), SetCookies: setCookies, rawBody: append([]byte(nil), data...)}, nil
}

func strictString(r *moejs.Realm, value moejs.Value) (string, error) {
	converted, err := r.ToGoStrict(value)
	if err != nil {
		return "", err
	}
	text, ok := converted.(string)
	if !ok {
		return "", r.TypeError("expected a string")
	}
	return text, nil
}

func storageSize(entries map[string]string) int {
	total := 0
	for key, value := range entries {
		total += len(key) + len(value)
	}
	return total
}

func (p *pluginRuntime) installGlobals() error {
	storage := map[string]any{
		"get": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			if value, ok := p.storage[key]; ok {
				return moejs.String(value), nil
			}
			return moejs.Null(), nil
		}),
		"set": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			value, err := strictString(r, moejs.Arg(args, 1))
			if err != nil {
				return moejs.Undefined(), err
			}
			if len(key) == 0 || len(key) > 256 {
				return moejs.Undefined(), errors.New("storage keys must be 1 to 256 bytes")
			}
			next := make(map[string]string, len(p.storage)+1)
			for existingKey, existingValue := range p.storage {
				next[existingKey] = existingValue
			}
			next[key] = value
			if storageSize(next) > 1024*1024 {
				return moejs.Undefined(), errors.New("source storage is full")
			}
			p.storage = next
			return moejs.Undefined(), p.saveStorage()
		}),
		"remove": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			key, err := strictString(r, moejs.Arg(args, 0))
			if err != nil {
				return moejs.Undefined(), err
			}
			delete(p.storage, key)
			return moejs.Undefined(), p.saveStorage()
		}),
		"clear": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			p.storage = map[string]string{}
			return moejs.Undefined(), p.saveStorage()
		}),
		"keys": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			keys := make([]string, 0, len(p.storage))
			for key := range p.storage {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			return r.FromGo(keys)
		}),
	}
	log := map[string]any{}
	for _, level := range []string{"debug", "info", "warn", "error"} {
		log[level] = moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return moejs.Undefined(), nil
		})
	}
	openkara := map[string]any{
		"request": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			var request pluginFetchRequest
			if err := p.rt.Unmarshal(moejs.Arg(args, 0), &request); err != nil {
				return moejs.Undefined(), err
			}
			bodyValue, err := p.rt.Get(moejs.Arg(args, 0), "body")
			if err != nil {
				return moejs.Undefined(), err
			}
			if !bodyValue.IsUndefined() && !bodyValue.IsNull() {
				body, err := bytesValue(r, bodyValue)
				if err != nil {
					return moejs.Undefined(), err
				}
				request.Body = body
			}
			callCtx := p.callContext
			if callCtx == nil {
				callCtx = context.Background()
			}
			response, err := p.performFetch(callCtx, request)
			if err != nil {
				return moejs.Undefined(), err
			}
			var body moejs.Value
			if strings.EqualFold(request.ResponseType, "bytes") {
				body, err = byteArrayValue(r, response.rawBody)
			} else {
				body, err = r.FromGo(response.Body)
			}
			if err != nil {
				return moejs.Undefined(), err
			}
			return r.FromGo(map[string]any{"status": response.Status, "url": response.URL, "headers": response.Headers, "setCookies": response.SetCookies, "body": body})
		}),
		"storage":  storage,
		"log":      log,
		"crypto":   p.cryptoAPI(),
		"encoding": p.encodingAPI(),
	}
	if err := p.rt.SetGlobal("openkara", openkara); err != nil {
		return err
	}
	return nil
}

func scalarString(r *moejs.Realm, args []moejs.Value, index int) (string, error) {
	value, err := r.ToString(moejs.Arg(args, index))
	if err != nil {
		return "", err
	}
	return value.GoString(), nil
}

func (p *pluginRuntime) storagePath() string {
	return filepath.Join(p.host.dataRoot, "source-storage", p.sourceID+".json")
}

func (p *pluginRuntime) loadStorage() error {
	data, err := os.ReadFile(p.storagePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var stored struct {
		OwnerBinding string            `json:"owner_binding"`
		Entries      map[string]string `json:"entries"`
	}
	if err := json.Unmarshal(data, &stored); err != nil || stored.OwnerBinding != p.ownerBinding {
		p.storage = map[string]string{}
		return nil
	}
	if stored.Entries != nil {
		p.storage = stored.Entries
	}
	return nil
}

func (p *pluginRuntime) saveStorage() error {
	if err := os.MkdirAll(filepath.Dir(p.storagePath()), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(map[string]any{"owner_binding": p.ownerBinding, "entries": p.storage})
	if err != nil {
		return err
	}
	tmp := p.storagePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.storagePath())
}

func digestHash(name string) (func() hash.Hash, error) {
	switch strings.ToLower(strings.ReplaceAll(name, "-", "")) {
	case "md5":
		return md5.New, nil
	case "sha1":
		return sha1.New, nil
	case "sha256":
		return sha256.New, nil
	case "sha384":
		return sha512.New384, nil
	case "sha512":
		return sha512.New, nil
	}
	return nil, errors.New("unsupported digest algorithm")
}

func byteArrayValue(r *moejs.Realm, data []byte) (moejs.Value, error) {
	object, err := r.NewUint8Array(data, nil)
	if err != nil {
		return moejs.Undefined(), err
	}
	return engine.ObjectValue(object), nil
}

func bytesValue(r *moejs.Realm, value moejs.Value) ([]byte, error) {
	converted, err := r.ToGoStrict(value)
	if err != nil {
		return nil, err
	}
	switch data := converted.(type) {
	case string:
		return []byte(data), nil
	case []byte:
		return data, nil
	case []any:
		out := make([]byte, len(data))
		for i, item := range data {
			n, ok := item.(float64)
			if !ok || n < 0 || n > 255 {
				return nil, r.TypeError("expected a Uint8Array, an ArrayBuffer or a string")
			}
			out[i] = byte(n)
		}
		return out, nil
	default:
		return nil, r.TypeError("expected a Uint8Array, an ArrayBuffer or a string")
	}
}

func bytesArg(r *moejs.Realm, args []moejs.Value, index int) ([]byte, error) {
	return bytesValue(r, moejs.Arg(args, index))
}

func optionalBytesProperty(p *pluginRuntime, object moejs.Value, name string) ([]byte, bool, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return nil, false, err
	}
	if value.IsUndefined() || value.IsNull() {
		return nil, false, nil
	}
	data, err := bytesValue(p.rt.Realm(), value)
	return data, true, err
}

func stringProperty(p *pluginRuntime, object moejs.Value, name string) (string, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return "", err
	}
	text, err := p.rt.Realm().ToString(value)
	if err != nil {
		return "", err
	}
	return text.GoString(), nil
}

func boolProperty(p *pluginRuntime, object moejs.Value, name string, fallback bool) (bool, error) {
	value, err := p.rt.Get(object, name)
	if err != nil {
		return false, err
	}
	if value.IsUndefined() || value.IsNull() {
		return fallback, nil
	}
	var out bool
	if err := p.rt.Unmarshal(value, &out); err != nil {
		return false, err
	}
	return out, nil
}

func (p *pluginRuntime) cryptoAPI() map[string]any {
	return map[string]any{
		"digest": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			algorithm, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			factory, err := digestHash(algorithm)
			if err != nil {
				return moejs.Undefined(), err
			}
			h := factory()
			h.Write(data)
			return byteArrayValue(r, h.Sum(nil))
		}),
		"hmac": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			algorithm, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			key, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := bytesArg(r, args, 2)
			if err != nil {
				return moejs.Undefined(), err
			}
			factory, err := digestHash(algorithm)
			if err != nil {
				return moejs.Undefined(), r.TypeError("unsupported HMAC algorithm")
			}
			h := hmac.New(factory, key)
			h.Write(data)
			return byteArrayValue(r, h.Sum(nil))
		}),
		"aesEncrypt": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return p.aesCrypto(r, args, true)
		}),
		"aesDecrypt": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			return p.aesCrypto(r, args, false)
		}),
		"rsaPublic": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			keyObject := moejs.Arg(args, 0)
			data, err := bytesArg(r, args, 1)
			if err != nil {
				return moejs.Undefined(), err
			}
			var modulus, exponent []byte
			pemValue, err := p.rt.Get(keyObject, "pem")
			if err != nil {
				return moejs.Undefined(), err
			}
			if !pemValue.IsUndefined() && !pemValue.IsNull() {
				pemText, err := scalarString(r, []moejs.Value{pemValue}, 0)
				if err != nil {
					return moejs.Undefined(), err
				}
				modulus, exponent, err = rsaPartsFromPEM(pemText)
				if err != nil {
					return moejs.Undefined(), err
				}
			} else {
				modulus, _, err = optionalBytesProperty(p, keyObject, "modulus")
				if err == nil {
					exponent, _, err = optionalBytesProperty(p, keyObject, "exponent")
				}
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			out, err := rsaPublic(modulus, exponent, data)
			if err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, out)
		}),
		"randomBytes": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			var count float64
			if err := p.rt.Unmarshal(moejs.Arg(args, 0), &count); err != nil {
				return moejs.Undefined(), err
			}
			if count < 0 || count > 64<<10 {
				return moejs.Undefined(), r.TypeError("random byte request is too large")
			}
			data := make([]byte, int(count))
			if _, err := rand.Read(data); err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, data)
		}),
	}
}

func (p *pluginRuntime) encodingAPI() map[string]any {
	return map[string]any{
		"hexEncode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(hex.EncodeToString(data)), nil
		}),
		"hexDecode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := hex.DecodeString(text)
			if err != nil {
				return moejs.Undefined(), r.TypeError("hex text is invalid")
			}
			return byteArrayValue(r, data)
		}),
		"base64Encode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			urlSafe, padding := false, true
			if len(args) > 1 && !moejs.Arg(args, 1).IsUndefined() && !moejs.Arg(args, 1).IsNull() {
				options := moejs.Arg(args, 1)
				urlSafe, err = boolProperty(p, options, "urlSafe", false)
				if err == nil {
					padding, err = boolProperty(p, options, "padding", true)
				}
				if err != nil {
					return moejs.Undefined(), err
				}
			}
			encoding := base64.StdEncoding
			if urlSafe {
				encoding = base64.URLEncoding
			}
			if !padding {
				encoding = encoding.WithPadding(base64.NoPadding)
			}
			return moejs.String(encoding.EncodeToString(data)), nil
		}),
		"base64Decode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			data, err := decodeBase64Flexible(text)
			if err != nil {
				return moejs.Undefined(), r.TypeError("base64 text is invalid")
			}
			return byteArrayValue(r, data)
		}),
		"utf8Encode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			text, err := scalarString(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return byteArrayValue(r, []byte(text))
		}),
		"utf8Decode": moejs.NativeFunc(func(r *moejs.Realm, this moejs.Value, args []moejs.Value) (moejs.Value, error) {
			data, err := bytesArg(r, args, 0)
			if err != nil {
				return moejs.Undefined(), err
			}
			return moejs.String(string(data)), nil
		}),
	}
}

func decodeBase64Flexible(text string) ([]byte, error) {
	encodings := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	if strings.ContainsAny(text, "-_") {
		encodings = []*base64.Encoding{base64.URLEncoding, base64.RawURLEncoding, base64.StdEncoding, base64.RawStdEncoding}
	}
	var last error
	for _, encoding := range encodings {
		data, err := encoding.DecodeString(text)
		if err == nil {
			return data, nil
		}
		last = err
	}
	return nil, errors.New("base64 text is invalid: " + last.Error())
}

func rsaPublic(modulus, exponent, data []byte) ([]byte, error) {
	n := new(big.Int).SetBytes(modulus)
	e := new(big.Int).SetBytes(exponent)
	m := new(big.Int).SetBytes(data)
	bits := uint(n.BitLen())
	if bits < 512 || bits > 8192 || e.Cmp(big.NewInt(3)) < 0 {
		return nil, errors.New("RSA key is unsupported")
	}
	if m.Cmp(n) >= 0 {
		return nil, errors.New("RSA input must be smaller than the modulus")
	}
	out := new(big.Int).Exp(m, e, n).Bytes()
	length := int((bits + 7) / 8)
	if len(out) < length {
		padded := make([]byte, length)
		copy(padded[length-len(out):], out)
		out = padded
	}
	return out, nil
}

func rsaPartsFromPEM(text string) ([]byte, []byte, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	var key any
	var err error
	if block.Type == "RSA PUBLIC KEY" {
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	} else {
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	}
	if err != nil {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, nil, errors.New("RSA public key PEM is invalid")
	}
	exponent := big.NewInt(int64(rsaKey.E)).Bytes()
	return rsaKey.N.Bytes(), exponent, nil
}

func pkcs7Pad(data []byte, size int) []byte {
	padding := size - len(data)%size
	for i := 0; i < padding; i++ {
		data = append(data, byte(padding))
	}
	return data
}

func pkcs7Unpad(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("AES input or padding is invalid")
	}
	padding := int(data[len(data)-1])
	if padding == 0 || padding > len(data) {
		return nil, errors.New("AES input or padding is invalid")
	}
	for _, b := range data[len(data)-padding:] {
		if int(b) != padding {
			return nil, errors.New("AES input or padding is invalid")
		}
	}
	return data[:len(data)-padding], nil
}

func (p *pluginRuntime) aesCrypto(r *moejs.Realm, args []moejs.Value, encrypt bool) (moejs.Value, error) {
	options := moejs.Arg(args, 0)
	mode, err := stringProperty(p, options, "mode")
	if err != nil {
		return moejs.Undefined(), err
	}
	key, _, err := optionalBytesProperty(p, options, "key")
	if err != nil {
		return moejs.Undefined(), err
	}
	iv, hasIV, err := optionalBytesProperty(p, options, "iv")
	if err != nil {
		return moejs.Undefined(), err
	}
	aad, _, err := optionalBytesProperty(p, options, "aad")
	if err != nil {
		return moejs.Undefined(), err
	}
	padding := true
	paddingValue, err := p.rt.Get(options, "padding")
	if err != nil {
		return moejs.Undefined(), err
	}
	if !paddingValue.IsUndefined() && !paddingValue.IsNull() {
		text, err := scalarString(r, []moejs.Value{paddingValue}, 0)
		if err != nil {
			return moejs.Undefined(), err
		}
		switch text {
		case "pkcs7":
			padding = true
		case "none":
			padding = false
		default:
			return moejs.Undefined(), r.TypeError("padding must be pkcs7 or none")
		}
	}
	input, err := bytesArg(r, args, 1)
	if err != nil {
		return moejs.Undefined(), err
	}
	if len(key) != 16 && len(key) != 24 && len(key) != 32 {
		return moejs.Undefined(), r.TypeError("AES key must be 16, 24 or 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return moejs.Undefined(), err
	}
	if !padding && len(input)%block.BlockSize() != 0 && mode != "ctr" && mode != "gcm" {
		return moejs.Undefined(), errors.New("AES input without padding must be a multiple of 16 bytes")
	}
	var output []byte
	switch strings.ToLower(mode) {
	case "cbc":
		if !hasIV || len(iv) != block.BlockSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		if encrypt {
			if padding {
				input = pkcs7Pad(input, block.BlockSize())
			}
			output = make([]byte, len(input))
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(output, input)
		} else {
			if len(input)%block.BlockSize() != 0 {
				return moejs.Undefined(), errors.New("AES input or padding is invalid")
			}
			output = make([]byte, len(input))
			cipher.NewCBCDecrypter(block, iv).CryptBlocks(output, input)
			if padding {
				output, err = pkcs7Unpad(output)
				if err != nil {
					return moejs.Undefined(), err
				}
			}
		}
	case "ctr":
		if !hasIV || len(iv) != block.BlockSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		output = make([]byte, len(input))
		cipher.NewCTR(block, iv).XORKeyStream(output, input)
	case "gcm":
		if len(key) != 16 && len(key) != 32 {
			return moejs.Undefined(), errors.New("AES-GCM key must be 16 or 32 bytes")
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return moejs.Undefined(), err
		}
		if !hasIV || len(iv) != gcm.NonceSize() {
			return moejs.Undefined(), r.TypeError("AES IV has the wrong length for this mode")
		}
		if encrypt {
			output = gcm.Seal(nil, iv, input, aad)
		} else {
			output, err = gcm.Open(nil, iv, input, aad)
			if err != nil {
				return moejs.Undefined(), errors.New("AES-GCM authentication failed")
			}
		}
	case "ecb":
		if hasIV {
			return moejs.Undefined(), errors.New("AES-ECB takes no IV")
		}
		if encrypt && padding {
			input = pkcs7Pad(input, block.BlockSize())
		}
		if len(input)%block.BlockSize() != 0 {
			return moejs.Undefined(), errors.New("AES input without padding must be a multiple of 16 bytes")
		}
		output = make([]byte, len(input))
		for offset := 0; offset < len(input); offset += block.BlockSize() {
			if encrypt {
				block.Encrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			} else {
				block.Decrypt(output[offset:offset+block.BlockSize()], input[offset:offset+block.BlockSize()])
			}
		}
		if !encrypt && padding {
			output, err = pkcs7Unpad(output)
			if err != nil {
				return moejs.Undefined(), err
			}
		}
	default:
		return moejs.Undefined(), r.TypeError("unsupported AES mode")
	}
	return byteArrayValue(r, output)
}

func (h *Host) CallSource(ctx context.Context, sourceID, method string, params any, out any) error {
	h.mu.Lock()
	p, err := h.runtimeLocked(sourceID)
	h.mu.Unlock()
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	hook, err := p.mod.Hook("default", method)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p.callContext = runCtx
	interrupted := make(chan struct{})
	stop := context.AfterFunc(runCtx, func() {
		p.loop.Interrupt(context.Cause(runCtx))
		close(interrupted)
	})
	var result moejs.Value
	runErr := p.loop.Run(func(rt *moejs.Runtime) error {
		var args []moejs.Value
		if params != nil {
			value, err := rt.FromGo(params)
			if err != nil {
				return err
			}
			args = append(args, value)
		}
		value, err := rt.Call(hook, args...)
		result = value
		return err
	})
	if !stop() {
		<-interrupted
	}
	p.rt.ClearInterrupt()
	p.rt.ReleaseCallData()
	p.callContext = nil
	if runErr != nil {
		return runErr
	}
	if state, promiseResult, ok := moejs.PromiseResult(result); ok {
		switch state {
		case moejs.PromiseFulfilled:
			result = promiseResult
		case moejs.PromiseRejected:
			return fmt.Errorf("plugin promise rejected: %v", promiseResult)
		default:
			return errors.New("plugin promise did not settle")
		}
	}
	if out == nil {
		return nil
	}
	return p.rt.Unmarshal(result, out)
}
