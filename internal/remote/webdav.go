package remote

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// WebDAVProvider stores repository objects below one WebDAV collection. ETags
// are revisions and manifest replacement uses If-Match/If-None-Match.
type WebDAVProvider struct {
	RootURL, Username, Password, Bearer string
	Client                              *http.Client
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
	basePath, err := url.PathUnescape(strings.TrimSuffix(base.EscapedPath(), "/"))
	if err != nil {
		basePath = strings.TrimSuffix(base.Path, "/")
	}
	joined := basePath
	if objectPath != "" {
		joined = path.Join(basePath, objectPath)
	}
	if strings.HasSuffix(objectPath, "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	out := *base
	out.Path, out.RawPath, out.RawQuery, out.Fragment = joined, "", "", ""
	return out.String(), nil
}
func (p *WebDAVProvider) request(ctx context.Context, method, objectPath string, body io.Reader, headers map[string]string) (*http.Response, error) {
	objectURL, err := p.objectURL(objectPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, objectURL, body)
	if err != nil {
		return nil, err
	}
	if p.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+p.Bearer)
	} else if p.Username != "" || p.Password != "" {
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
func parseDAVTime(value string) int64 {
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC3339, http.TimeFormat} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}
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
func davMeta(prop davProp) ObjectMeta {
	size, _ := strconv.ParseUint(strings.TrimSpace(prop.ContentLength), 10, 64)
	etag := normalizeETag(prop.ETag)
	return ObjectMeta{Size: size, Revision: etag, ETag: etag, ModifiedAtMS: parseDAVTime(prop.LastModified)}
}
func firstProp(response davResponse) davProp {
	if len(response.Propstat) == 0 {
		return davProp{}
	}
	return response.Propstat[0].Prop
}
func (p *WebDAVProvider) stat(ctx context.Context, objectPath string) (ObjectMeta, error) {
	responses, err := p.propfind(ctx, objectPath, "0")
	if err != nil {
		return ObjectMeta{}, err
	}
	if len(responses) == 0 {
		return ObjectMeta{}, ErrNotFound
	}
	prop := firstProp(responses[0])
	if prop.collection() {
		return ObjectMeta{}, fmt.Errorf("%w: %s is a collection", ErrIntegrity, objectPath)
	}
	return davMeta(prop), nil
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
func (p *WebDAVProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	out := make([]ListedObject, 0)
	var walk func(string) error
	walk = func(dir string) error {
		responses, err := p.propfind(ctx, dir, "1")
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, response := range responses {
			relative, ok := hrefRelativeToRoot(p.RootURL, response.Href)
			if !ok || relative == strings.TrimSuffix(dir, "/") {
				continue
			}
			prop := firstProp(response)
			if prop.collection() {
				if err := walk(relative); err != nil {
					return err
				}
			} else {
				out = append(out, ListedObject{Path: relative, Meta: davMeta(prop)})
			}
		}
		return nil
	}
	if err := walk(prefix); err != nil {
		return nil, err
	}
	return out, nil
}
func (p *WebDAVProvider) Get(ctx context.Context, objectPath string) ([]byte, ObjectMeta, error) {
	return p.GetRange(ctx, objectPath, 0, ^uint64(0))
}
func (p *WebDAVProvider) GetRange(ctx context.Context, objectPath string, offset, length uint64) ([]byte, ObjectMeta, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return nil, ObjectMeta{}, err
	}
	if length == 0 {
		meta, err := p.stat(ctx, objectPath)
		return []byte{}, meta, err
	}
	headers := map[string]string{}
	if length != ^uint64(0) {
		headers["Range"] = fmt.Sprintf("bytes=%d-%d", offset, offset+length-1)
	} else if offset != 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", offset)
	}
	resp, err := p.request(ctx, http.MethodGet, objectPath, nil, headers)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return nil, ObjectMeta{}, mapHTTPStatusError(resp, "WebDAV")
	}
	data, err := readRangeResponse(resp, offset, length)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	meta := ObjectMeta{Size: uint64(len(data))}
	meta.Revision, meta.ETag = normalizeETag(resp.Header.Get("ETag")), normalizeETag(resp.Header.Get("ETag"))
	if parsed, err := strconv.ParseUint(resp.Header.Get("Content-Length"), 10, 64); err == nil {
		meta.Size = parsed
	}
	if resp.StatusCode == http.StatusPartialContent {
		if slash := strings.LastIndex(resp.Header.Get("Content-Range"), "/"); slash >= 0 {
			if total, err := strconv.ParseUint(strings.TrimSpace(resp.Header.Get("Content-Range")[slash+1:]), 10, 64); err == nil {
				meta.Size = total
			}
		}
	}
	return data, meta, nil
}
func (p *WebDAVProvider) put(ctx context.Context, objectPath string, data []byte, headers map[string]string) (ObjectMeta, error) {
	if err := ValidateObjectPath(objectPath); err != nil {
		return ObjectMeta{}, err
	}
	if dir := path.Dir(objectPath); dir != "." && dir != "/" {
		if err := p.EnsureDir(ctx, dir); err != nil {
			return ObjectMeta{}, err
		}
	}
	resp, err := p.request(ctx, http.MethodPut, objectPath, bytes.NewReader(data), headers)
	if err != nil {
		return ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, mapHTTPStatusError(resp, "WebDAV")
	}
	etag := normalizeETag(resp.Header.Get("ETag"))
	if etag == "" {
		if meta, err := p.stat(ctx, objectPath); err == nil {
			return meta, nil
		}
	}
	return ObjectMeta{Size: uint64(len(data)), Revision: etag, ETag: etag, ModifiedAtMS: time.Now().UnixMilli()}, nil
}
func (p *WebDAVProvider) PutImmutable(ctx context.Context, objectPath string, data []byte) (ObjectMeta, error) {
	return p.put(ctx, objectPath, data, map[string]string{"If-None-Match": "*"})
}
func (p *WebDAVProvider) PutCAS(ctx context.Context, objectPath string, data []byte, expectedRevision *string) (ObjectMeta, error) {
	headers := map[string]string{"If-None-Match": "*"}
	if expectedRevision != nil {
		revision := *expectedRevision
		if !strings.HasPrefix(revision, "\"") && !strings.HasPrefix(revision, "W/") {
			revision = "\"" + revision + "\""
		}
		headers = map[string]string{"If-Match": revision}
	}
	return p.put(ctx, objectPath, data, headers)
}
func (p *WebDAVProvider) Delete(ctx context.Context, objectPath string) error {
	if err := ValidateObjectPath(objectPath); err != nil {
		return err
	}
	resp, err := p.request(ctx, http.MethodDelete, objectPath, nil, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return mapHTTPStatusError(resp, "WebDAV")
	}
	return nil
}
func (p *WebDAVProvider) EnsureDir(ctx context.Context, dir string) error {
	if dir == "" || dir == "." || dir == "/" {
		return nil
	}
	if err := validatePrefix(dir); err != nil {
		return err
	}
	current := ""
	for _, part := range strings.Split(strings.Trim(dir, "/"), "/") {
		if current == "" {
			current = part
		} else {
			current += "/" + part
		}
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
func (p *WebDAVProvider) TestConnection(ctx context.Context) error {
	_, err := p.propfind(ctx, "", "0")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// JoinWebDAVRootURL joins serverURL and rootPath without doubling a server
// path prefix already present in rootPath.
func JoinWebDAVRootURL(serverURL, rootPath string) (string, error) {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return "", err
	}
	serverPath := strings.Trim(parsed.Path, "/")
	trimmed := strings.Trim(rootPath, "/")
	relative := trimmed
	if serverPath != "" && (trimmed == serverPath || strings.HasPrefix(trimmed, serverPath+"/")) {
		relative = strings.TrimPrefix(strings.TrimPrefix(trimmed, serverPath), "/")
	}
	out := *parsed
	out.Path = path.Join(parsed.Path, relative)
	if !strings.HasSuffix(out.Path, "/") {
		out.Path += "/"
	}
	out.RawPath, out.RawQuery, out.Fragment = "", "", ""
	return out.String(), nil
}
