package remote

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
)

type WebDAVProvider struct {
	RootURL, Username, Password string
	Client                      *http.Client
}

func NewWebDAVProvider(rootURL, username, password string, client *http.Client) (*WebDAVProvider, error) {
	parsed, err := url.Parse(rootURL)
	if err != nil {
		return nil, fmt.Errorf("parse WebDAV root URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("WebDAV root URL must be HTTP(S): %q", rootURL)
	}
	if !strings.HasSuffix(rootURL, "/") {
		rootURL += "/"
	}
	return &WebDAVProvider{RootURL: rootURL, Username: username, Password: password, Client: httpClientOrDefault(client)}, nil
}
func (p *WebDAVProvider) objectURL(objectPath string) (string, error) {
	if objectPath != "" {
		if err := ValidateObjectPath(strings.TrimSuffix(objectPath, "/")); err != nil {
			return "", err
		}
	}
	base, err := url.Parse(p.RootURL)
	if err != nil {
		return "", err
	}
	joined := strings.TrimSuffix(base.Path, "/")
	if objectPath != "" {
		joined = path.Join(joined, objectPath)
	}
	if strings.HasSuffix(objectPath, "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	out := *base
	out.Path, out.RawPath, out.RawQuery, out.Fragment = joined, "", "", ""
	return out.String(), nil
}
func (p *WebDAVProvider) request(ctx context.Context, method, objectPath string, body io.Reader, headers map[string]string) (*http.Response, error) {
	return p.requestWithLength(ctx, method, objectPath, body, headers, -1)
}
func (p *WebDAVProvider) requestWithLength(ctx context.Context, method, objectPath string, body io.Reader, headers map[string]string, size int64) (*http.Response, error) {
	objectURL, err := p.objectURL(objectPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, objectURL, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	if p.Username != "" || p.Password != "" {
		req.SetBasicAuth(p.Username, p.Password)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	return httpClientOrDefault(p.Client).Do(req)
}

type davMultistatus struct {
	Responses []davResponse `xml:"response"`
}
type davResponse struct {
	Href     string        `xml:"href"`
	Propstat []davPropstat `xml:"propstat"`
}
type davPropstat struct {
	Prop davProp `xml:"prop"`
}
type davResourceType struct {
	Collection *struct{} `xml:"collection"`
}
type davProp struct {
	DisplayName   string          `xml:"displayname"`
	ContentLength string          `xml:"getcontentlength"`
	ETag          string          `xml:"getetag"`
	LastModified  string          `xml:"getlastmodified"`
	ResourceType  davResourceType `xml:"resourcetype"`
}

func (p davProp) collection() bool { return p.ResourceType.Collection != nil }
func normalizeETag(value string) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(value), "W/"), "\"")
}
func (p *WebDAVProvider) propfind(ctx context.Context, objectPath, depth string) ([]davResponse, error) {
	body := strings.NewReader(`<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop><displayname/><getcontentlength/><getetag/><getlastmodified/><resourcetype/></prop></propfind>`)
	resp, err := p.request(ctx, "PROPFIND", objectPath, body, map[string]string{"Depth": depth, "Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 207 && resp.StatusCode != http.StatusOK {
		return nil, mapHTTPStatusError(resp, "WebDAV")
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	var multistatus davMultistatus
	if err := xml.Unmarshal(payload, &multistatus); err != nil {
		return nil, fmt.Errorf("parse WebDAV PROPFIND response: %w", err)
	}
	return multistatus.Responses, nil
}
func firstProp(response davResponse) davProp {
	if len(response.Propstat) == 0 {
		return davProp{}
	}
	return response.Propstat[0].Prop
}
func davRevSize(prop davProp) (string, int64) {
	size, _ := strconv.ParseInt(strings.TrimSpace(prop.ContentLength), 10, 64)
	rev := normalizeETag(prop.ETag)
	if rev == "" {
		rev = strings.TrimSpace(prop.LastModified)
	}
	return rev, size
}
func (p *WebDAVProvider) Stat(ctx context.Context, objectPath string) (string, int64, error) {
	responses, err := p.propfind(ctx, objectPath, "0")
	if err != nil {
		return "", 0, err
	}
	if len(responses) == 0 {
		return "", 0, ErrNotFound
	}
	prop := firstProp(responses[0])
	if prop.collection() {
		return "", 0, ErrNotFound
	}
	rev, size := davRevSize(prop)
	return rev, size, nil
}
func (p *WebDAVProvider) ReadRange(ctx context.Context, objectPath string, off, n int64) (io.ReadCloser, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return nil, err
	}
	if n == 0 {
		return emptyRangeReader(), nil
	}
	headers := rangeHeader(off, n)
	resp, err := p.request(ctx, http.MethodGet, objectPath, nil, headers)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		defer resp.Body.Close()
		return nil, mapHTTPStatusError(resp, "WebDAV")
	}
	return resp.Body, nil
}
func (p *WebDAVProvider) EnsureDir(ctx context.Context, dir string) error {
	if err := validatePrefix(dir); err != nil {
		return err
	}
	for _, current := range directoryChain(dir) {
		resp, err := p.request(ctx, "MKCOL", current, nil, nil)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusMethodNotAllowed || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
			continue
		}
		if resp.StatusCode == http.StatusConflict {
			return fmt.Errorf("WebDAV parent collection for %q is missing", current)
		}
		return fmt.Errorf("WebDAV MKCOL %q failed with status %d", current, resp.StatusCode)
	}
	return nil
}
func (p *WebDAVProvider) Put(ctx context.Context, objectPath string, r io.Reader, size int64, ifRev string) (string, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return "", err
	}
	if dir := path.Dir(objectPath); dir != "." && dir != "/" {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return "", err
		}
	}
	headers := map[string]string{"If-None-Match": "*"}
	if ifRev != "" {
		revision := ifRev
		if !strings.HasPrefix(revision, "\"") && !strings.HasPrefix(revision, "W/") {
			revision = "\"" + revision + "\""
		}
		headers = map[string]string{"If-Match": revision}
	}
	resp, err := p.requestWithLength(ctx, http.MethodPut, objectPath, r, headers, size)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", mapHTTPStatusError(resp, "WebDAV")
	}
	etag := normalizeETag(resp.Header.Get("ETag"))
	if etag == "" {
		etag, _, _ = p.Stat(ctx, objectPath)
	}
	return etag, nil
}
func hrefRelativeToRoot(rootURL, href string) (string, bool) {
	root, err := url.Parse(rootURL)
	if err != nil {
		return "", false
	}
	parsed, err := url.Parse(href)
	if err != nil || (parsed.Host != "" && !strings.EqualFold(parsed.Host, root.Host)) {
		return "", false
	}
	rootEscaped := root.EscapedPath()
	if !strings.HasSuffix(rootEscaped, "/") {
		rootEscaped += "/"
	}
	if !strings.HasPrefix(parsed.EscapedPath(), rootEscaped) {
		return "", false
	}
	relative, err := url.PathUnescape(strings.TrimPrefix(parsed.EscapedPath(), rootEscaped))
	return strings.TrimSuffix(relative, "/"), err == nil
}
func (p *WebDAVProvider) deleteObject(ctx context.Context, objectPath string) error {
	resp, err := p.request(ctx, http.MethodDelete, objectPath, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "WebDAV")
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (p *WebDAVProvider) DeleteFolderIfEmpty(ctx context.Context, objectPath string) error {
	if err := validatePrefix(objectPath); err != nil {
		return err
	}
	responses, err := p.propfind(ctx, objectPath, "1")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	self := strings.TrimSuffix(objectPath, "/")
	children := 0
	for _, response := range responses {
		relative, ok := hrefRelativeToRoot(p.RootURL, response.Href)
		if ok && relative == self {
			continue
		}
		children++
	}
	if children != 0 {
		return nil
	}
	return p.deleteObject(ctx, objectPath)
}

func (p *WebDAVProvider) Delete(ctx context.Context, objectPath string) error {
	if objectPath == "" {
		return p.DeleteFolderIfEmpty(ctx, objectPath)
	}
	return p.deleteObject(ctx, objectPath)
}

func (p *WebDAVProvider) ListDirs(ctx context.Context, objectPath string) ([]Dir, error) {
	if err := validatePrefix(objectPath); err != nil {
		return nil, err
	}
	responses, err := p.propfind(ctx, objectPath, "1")
	if errors.Is(err, ErrNotFound) {
		return []Dir{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Dir{}
	self := strings.TrimSuffix(objectPath, "/")
	for _, response := range responses {
		relative, ok := hrefRelativeToRoot(p.RootURL, response.Href)
		if !ok || relative == self {
			continue
		}
		if prop := firstProp(response); prop.collection() {
			name := prop.DisplayName
			if name == "" {
				name = path.Base(relative)
			}
			out = append(out, Dir{Name: name, Path: relative})
		}
	}
	return out, nil
}

func (p *WebDAVProvider) ListFiles(ctx context.Context, objectPath string, pageSize int, yield func([]ListedFile) error) error {
	if err := validatePrefix(objectPath); err != nil {
		return err
	}
	pageSize = listFilesPageSize(pageSize)
	page := make([]ListedFile, 0, pageSize)
	flush := func() error {
		if len(page) == 0 {
			return nil
		}
		out := append([]ListedFile(nil), page...)
		page = page[:0]
		return yield(out)
	}
	add := func(file ListedFile) error {
		page = append(page, file)
		if len(page) == pageSize {
			return flush()
		}
		return nil
	}
	rootDir := strings.TrimSuffix(objectPath, "/")
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		responses, err := p.propfind(ctx, dir, "1")
		if errors.Is(err, ErrNotFound) {
			if dir == rootDir {
				return err
			}
			return nil
		}
		if err != nil {
			return err
		}
		self := strings.TrimSuffix(dir, "/")
		dirs := []string{}
		for _, response := range responses {
			relative, ok := hrefRelativeToRoot(p.RootURL, response.Href)
			if !ok || relative == self || relative == "" {
				continue
			}
			if isIgnoredRemotePath(relative) {
				continue
			}
			prop := firstProp(response)
			if prop.collection() {
				dirs = append(dirs, relative)
				continue
			}
			rev, size := davRevSize(prop)
			if err := add(ListedFile{Path: relative, Size: size, Revision: rev}); err != nil {
				return err
			}
		}
		sort.Strings(dirs)
		for _, child := range dirs {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(strings.TrimSuffix(objectPath, "/")); err != nil {
		return err
	}
	return flush()
}

func (p *WebDAVProvider) TestConnection(ctx context.Context) error {
	_, err := p.propfind(ctx, "", "0")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
func webDAVRelativeRootPath(serverURL, rootPath string) (string, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return "", err
	}
	serverPath := strings.Trim(parsed.Path, "/")
	trimmed := strings.Trim(rootPath, "/")
	if serverPath != "" && (trimmed == serverPath || strings.HasPrefix(trimmed, serverPath+"/")) {
		trimmed = strings.TrimPrefix(strings.TrimPrefix(trimmed, serverPath), "/")
	}
	return trimmed, nil
}

func JoinWebDAVRootURL(serverURL, rootPath string) (string, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return "", err
	}
	relative, err := webDAVRelativeRootPath(serverURL, rootPath)
	if err != nil {
		return "", err
	}
	out := *parsed
	out.Path = path.Join(parsed.Path, relative)
	if !strings.HasSuffix(out.Path, "/") {
		out.Path += "/"
	}
	out.RawPath, out.RawQuery, out.Fragment = "", "", ""
	return out.String(), nil
}

// ensureWebDAVRemoteRoot creates the library folder on the server, so the
// first upload into a new repository does not fail with 409 Conflict.
func ensureWebDAVRemoteRoot(ctx context.Context, serverURL, rootPath, username, password string, client *http.Client) error {
	relative, err := webDAVRelativeRootPath(serverURL, rootPath)
	if err != nil || relative == "" {
		return err
	}
	provider, err := NewWebDAVProvider(serverURL, username, password, client)
	if err != nil {
		return err
	}
	return provider.EnsureDir(ctx, relative)
}
