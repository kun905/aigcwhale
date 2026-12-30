package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/publicsuffix"
)

// UploadRHVideoMedia uses the selected video account. The caller has already
// validated the private snapshot and rewound it. Only a synthetic name goes
// upstream. Never log the response, the returned capability or transport errors.
func (s *OpenAIGatewayService) UploadRHVideoMedia(ctx context.Context, a *Account, file io.Reader, size int64, mimeType string) (string, error) {
	if s == nil || s.httpUpstream == nil || !IsRHVideoAccount(a) || a.Platform != PlatformOpenAI ||
		a.Type != AccountTypeAPIKey || !a.SupportsOpenAIEndpointCapability(OpenAIEndpointCapabilitySeedance) ||
		file == nil || size <= 0 || ctx.Err() != nil {
		return "", ErrLauncherMediaUnavailable
	}
	key := strings.TrimSpace(a.GetCredential("api_key"))
	if _, err := s.validateUpstreamBaseURL(rhVideoBase); err != nil || key == "" || strings.ContainsAny(key, "\r\n") {
		return "", ErrLauncherMediaUnavailable
	}
	var ext, kind string
	for suffix, format := range launcherMediaTypes {
		if format.mime == mimeType && size <= format.maxBytes {
			ext, kind = suffix, format.kind
			break
		}
	}
	if ext == "" {
		return "", ErrLauncherMediaUnavailable
	}

	// Buffer only the multipart framing. A 50 MiB clip streams from disk with
	// a known Content-Length, no pipe goroutine and no replayable request body.
	var frame bytes.Buffer
	writer := multipart.NewWriter(&frame)
	_, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {multipart.FileContentDisposition("file", "reference."+ext)},
		"Content-Type":        {mimeType},
	})
	if err != nil {
		return "", ErrLauncherMediaUnavailable
	}
	offset := frame.Len()
	if err := writer.Close(); err != nil {
		return "", ErrLauncherMediaUnavailable
	}
	body := io.MultiReader(bytes.NewReader(frame.Bytes()[:offset]), io.LimitReader(file, size), bytes.NewReader(frame.Bytes()[offset:]))
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	ctx = WithHTTPUpstreamRedirectsDisabled(WithHTTPUpstreamPublicHostsOnly(ctx))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rhVideoBase+"/media/upload/binary", body)
	if err != nil {
		return "", ErrLauncherMediaUnavailable
	}
	req.ContentLength = size + int64(frame.Len())
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	proxy := ""
	if a.ProxyID != nil {
		if a.Proxy == nil {
			return "", ErrLauncherMediaUnavailable
		}
		proxy = a.Proxy.URL()
	}
	resp, err := s.httpUpstream.Do(req, proxy, a.ID, a.Concurrency)
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
	}
	if err != nil || resp == nil || resp.Body == nil || resp.StatusCode != http.StatusOK {
		return "", ErrLauncherMediaUnavailable
	}
	const maxResponse = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || ctx.Err() != nil {
		return "", ErrLauncherMediaUnavailable
	}
	var receipt struct {
		Code json.RawMessage `json:"code"`
		Data struct {
			Type string          `json:"type"`
			Size json.RawMessage `json:"size"`
			URL  string          `json:"download_url"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &receipt) != nil {
		return "", ErrLauncherMediaUnavailable
	}
	code := rhVideoNumber(receipt.Code)
	if (code != "0" && code != "200") || receipt.Data.Type != kind ||
		rhVideoNumber(receipt.Data.Size) != strconv.FormatInt(size, 10) ||
		!validRHUploadURL(receipt.Data.URL) {
		return "", ErrLauncherMediaUnavailable
	}
	return receipt.Data.URL, nil
}

var rhUploadHostLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// A CDN URL is passed back to RunningHub as an opaque reference. We never
// fetch it locally or use it as the destination for authenticated requests.
func validRHUploadURL(raw string) bool {
	if len(raw) > 4096 || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "#\\") {
		return false
	}
	for i := range len(raw) {
		if raw[i] <= ' ' || raw[i] >= 0x7f {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || len(u.Host) > 253 || u.Host != u.Hostname() ||
		u.Path == "" || u.Path == "/" || u.Path != path.Clean(u.Path) {
		return false
	}
	decoded, err := url.PathUnescape(raw)
	if err != nil || strings.Contains(decoded, "\\") || strings.IndexFunc(decoded, unicode.IsControl) >= 0 {
		return false
	}
	host := strings.ToLower(u.Host)
	if host == "aigcwhale.top" || strings.HasSuffix(host, ".aigcwhale.top") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !rhUploadHostLabel.MatchString(label) {
			return false
		}
	}
	// A delegated public TLD excludes IP literals, legacy numeric addresses
	// and private suffixes without a DNS lookup on user-facing requests.
	_, icann := publicsuffix.PublicSuffix(labels[len(labels)-1])
	return len(labels) > 1 && icann
}
