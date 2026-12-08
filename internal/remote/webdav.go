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
// are used as revisions and manifest replacement uses If-Match/If-None-Match.
type WebDAVProvider struct {
	RootURL  string
	Username string
	Password string
	Bearer   string
	Client   *http.Client
}

func NewWebDAVProvider(rootURL, username, password string, client *http.Client) (*WebDAVProvider, error) {
	parsed, err := url.Parse(rootURL)
	if err != nil {
		return nil, fmt.Errorf("parse WebDAV root URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("WebDAV root URL must be HTTP(S): %q", rootURL)
	}
	if client == nil {
		client = http.DefaultClient
	}
	if !strings.HasSuffix(rootURL, "/") {
		rootURL += "/"
	}
	return &WebDAVProvider{RootURL: rootURL, Username: username, Password: password, Client: client}, nil
}

func (p *WebDAVProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return http.DefaultClient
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
	basePath := strings.TrimSuffix(base.EscapedPath(), "/")
	decodedBase, err := url.PathUnescape(basePath)
	if err != nil {
		decodedBase = base.Path
	}
	joined := decodedBase
	if objectPath != "" {
		joined = path.Join(decodedBase, objectPath)
	}
	if strings.HasSuffix(objectPath, "/") && !strings.HasSuffix(joined, "/") {
		joined += "/"
	}
	copy := *base
	copy.Path = joined
	copy.RawPath = ""
	copy.RawQuery = ""
	copy.Fragment = ""
	return copy.String(), nil
}

func (p *WebDAVProvider) request(ctx context.Context, method, objectPath string, body io.Reader, headers map[string]string) (*http.Response, error) {
	url, err := p.objectURL(objectPath)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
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
	return p.httpClient().Do(req)
}

func webdavErrorStatus(resp *http.Response, objectPath string) error {
	switch resp.StatusCode {
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusPreconditionFailed, http.StatusConflict:
		return ErrConflict
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: WebDAV status %d", ErrAuthRequired, resp.StatusCode)
	default:
		return fmt.Errorf("WebDAV %s failed with status %d", objectPath, resp.StatusCode)
	}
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

type davProp struct {
	DisplayName     string `xml:"displayname"`
	ContentLength   string `xml:"getcontentlength"`
	ETag            string `xml:"getetag"`
	LastModified    string `xml:"getlastmodified"`
	ResourceTypeXML string `xml:"resourcetype"`
	IsCollection    bool   `xml:"-"`
}

func (p *davProp) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {
	type prop struct {
		DisplayName   string `xml:"displayname"`
		ContentLength string `xml:"getcontentlength"`
		ETag          string `xml:"getetag"`
		LastModified  string `xml:"getlastmodified"`
	}
	var decoded prop
	var sawCollection bool
	for {
		token, err := d.Token()
		if err != nil {
			return err
		}
		switch value := token.(type) {
		case xml.StartElement:
			switch value.Name.Local {
			case "displayname":
				var text string
				if err := d.DecodeElement(&text, &value); err != nil {
					return err
				}
				decoded.DisplayName = text
			case "getcontentlength":
				var text string
				if err := d.DecodeElement(&text, &value); err != nil {
					return err
				}
				decoded.ContentLength = text
			case "getetag":
				var text string
				if err := d.DecodeElement(&text, &value); err != nil {
					return err
				}
				decoded.ETag = text
			case "getlastmodified":
				var text string
				if err := d.DecodeElement(&text, &value); err != nil {
					return err
				}
				decoded.LastModified = text
			case "resourcetype":
				for {
					inner, err := d.Token()
					if err != nil {
						return err
					}
					if start, ok := inner.(xml.StartElement); ok && start.Name.Local == "collection" {
						sawCollection = true
					}
					if end, ok := inner.(xml.EndElement); ok && end.Name.Local == "resourcetype" {
						break
					}
				}
			default:
				if err := d.Skip(); err != nil {
					return err
				}
			}
		case xml.EndElement:
			if value.Name.Local == start.Name.Local {
				p.DisplayName = decoded.DisplayName
				p.ContentLength = decoded.ContentLength
				p.ETag = decoded.ETag
				p.LastModified = decoded.LastModified
				p.IsCollection = sawCollection
				return nil
			}
		}
	}
}

func parseDAVTime(value string) int64 {
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC3339, http.TimeFormat} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli()
		}
	}
	return 0
}

func normalizeETag(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "W/")
	return strings.Trim(value, "\"")
}

func (p *WebDAVProvider) propfind(ctx context.Context, objectPath, depth string) ([]davResponse, error) {
	body := strings.NewReader(`<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:"><prop><displayname/><getcontentlength/><getetag/><getlastmodified/><resourcetype/></prop></propfind>`)
	resp, err := p.request(ctx, "PROPFIND", objectPath, body, map[string]string{
		"Depth":        depth,
		"Content-Type": "application/xml; charset=utf-8",
	})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if resp.StatusCode != 207 && resp.StatusCode != http.StatusOK {
		return nil, webdavErrorStatus(resp, objectPath)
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

func (p *WebDAVProvider) stat(ctx context.Context, objectPath string) (ObjectMeta, error) {
	responses, err := p.propfind(ctx, objectPath, "0")
	if err != nil {
		return ObjectMeta{}, err
	}
	if len(responses) == 0 {
		return ObjectMeta{}, ErrNotFound
	}
	prop := firstProp(responses[0])
	if prop.IsCollection {
		return ObjectMeta{}, fmt.Errorf("%w: %s is a collection", ErrIntegrity, objectPath)
	}
	size, _ := strconv.ParseUint(strings.TrimSpace(prop.ContentLength), 10, 64)
	etag := normalizeETag(prop.ETag)
	return ObjectMeta{Size: size, Revision: etag, ETag: etag, ModifiedAtMS: parseDAVTime(prop.LastModified)}, nil
}

func hrefRelativeToRoot(rootURL, href string) (string, bool) {
	parsedRoot, err := url.Parse(rootURL)
	if err != nil {
		return "", false
	}
	parsedHref, err := url.Parse(href)
	if err != nil {
		return "", false
	}
	hrefPath := parsedHref.EscapedPath()
	if parsedHref.Host != "" && !strings.EqualFold(parsedHref.Host, parsedRoot.Host) {
		return "", false
	}
	if !strings.HasSuffix(parsedRoot.Path, "/") {
		parsedRoot.Path += "/"
	}
	rootEscaped := parsedRoot.EscapedPath()
	if !strings.HasSuffix(rootEscaped, "/") {
		rootEscaped += "/"
	}
	if !strings.HasPrefix(hrefPath, rootEscaped) {
		return "", false
	}
	relativeEscaped := strings.TrimPrefix(hrefPath, rootEscaped)
	relative, err := url.PathUnescape(relativeEscaped)
	if err != nil {
		return "", false
	}
	return strings.TrimSuffix(relative, "/"), true
}

func (p *WebDAVProvider) List(ctx context.Context, prefix string) ([]ListedObject, error) {
	if err := validatePrefix(prefix); err != nil {
		return nil, err
	}
	// RFC-compliant depth is 1, so recurse collection by collection. Most
	// repositories are shallow and immutable object paths cluster under a few
	// directories; avoiding Depth:infinity also keeps this portable to servers
	// that reject it.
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
			if prop.IsCollection {
				if err := walk(relative); err != nil {
					return err
				}
				continue
			}
			size, _ := strconv.ParseUint(strings.TrimSpace(prop.ContentLength), 10, 64)
			etag := normalizeETag(prop.ETag)
			out = append(out, ListedObject{Path: relative, Meta: ObjectMeta{Size: size, Revision: etag, ETag: etag, ModifiedAtMS: parseDAVTime(prop.LastModified)}})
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
	headers := map[string]string{}
	if length != ^uint64(0) {
		if length == 0 {
			meta, err := p.stat(ctx, objectPath)
			if err != nil {
				return nil, ObjectMeta{}, err
			}
			return []byte{}, meta, nil
		}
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
		return nil, ObjectMeta{}, webdavErrorStatus(resp, objectPath)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	if headers["Range"] != "" && resp.StatusCode != http.StatusPartialContent {
		if offset != 0 || uint64(len(data)) > length {
			return nil, ObjectMeta{}, fmt.Errorf("%w: WebDAV server ignored Range", ErrIntegrity)
		}
	}
	etag := normalizeETag(resp.Header.Get("ETag"))
	size := uint64(len(data))
	if contentLength := resp.Header.Get("Content-Length"); contentLength != "" {
		if parsed, err := strconv.ParseUint(contentLength, 10, 64); err == nil {
			size = parsed
		}
	}
	if resp.StatusCode == http.StatusPartialContent {
		// For ranged object metadata Size is the full object size when
		// Content-Range exposes it.
		contentRange := resp.Header.Get("Content-Range")
		if slash := strings.LastIndex(contentRange, "/"); slash >= 0 {
			if total, err := strconv.ParseUint(strings.TrimSpace(contentRange[slash+1:]), 10, 64); err == nil {
				size = total
			}
		}
	}
	return data, ObjectMeta{Size: size, Revision: etag, ETag: etag}, nil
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
	if resp.StatusCode == http.StatusPreconditionFailed || resp.StatusCode == http.StatusConflict {
		return ObjectMeta{}, ErrConflict
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, webdavErrorStatus(resp, objectPath)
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
	headers := map[string]string{}
	if expectedRevision == nil {
		headers["If-None-Match"] = "*"
	} else {
		revision := *expectedRevision
		if !strings.HasPrefix(revision, "\"") && !strings.HasPrefix(revision, "W/") {
			revision = "\"" + revision + "\""
		}
		headers["If-Match"] = revision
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
		return webdavErrorStatus(resp, objectPath)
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
	parts := strings.Split(strings.Trim(dir, "/"), "/")
	current := ""
	for _, part := range parts {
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
		if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusMethodNotAllowed {
			continue
		}
		if resp.StatusCode == http.StatusConflict {
			return fmt.Errorf("WebDAV parent collection for %q is missing", current)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			continue
		}
		return webdavErrorStatus(resp, current)
	}
	return nil
}

func (p *WebDAVProvider) TestConnection(ctx context.Context) error {
	_, err := p.propfind(ctx, "", "0")
	if errors.Is(err, ErrNotFound) {
		// The collection can be created by EnsureDir; auth and PROPFIND support
		// are the things this probe must establish.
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
		relative = strings.TrimPrefix(trimmed, serverPath)
		relative = strings.TrimPrefix(relative, "/")
	}
	copy := *parsed
	copy.Path = path.Join(parsed.Path, relative)
	if !strings.HasSuffix(copy.Path, "/") {
		copy.Path += "/"
	}
	copy.RawPath = ""
	copy.RawQuery = ""
	copy.Fragment = ""
	return copy.String(), nil
}
