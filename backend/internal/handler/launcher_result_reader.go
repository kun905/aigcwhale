package handler

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/tidwall/gjson"
)

// The caller has already validated a single upstream image item, an HTTP
// 200 response and a deferred usage callback. No client-supplied URL enters
// this code. Never log the URL or an error from HTTP, DNS or the decoder.
type launcherResultReader struct {
	policy    urlvalidator.ValidationOptions
	transport http.RoundTripper
	slots     chan struct{}
}

func newLauncherResultReader(cfg *config.Config) *launcherResultReader {
	dl := &launcherResultReader{slots: make(chan struct{}, 4)}
	if a := cfg.Security.URLAllowlist; a.Enabled {
		dl.policy.RequireAllowlist = true
		dl.policy.AllowedHosts = append([]string(nil), a.UpstreamHosts...)
	}
	// No environment proxy, connection reuse, redirects, cookies, automatic
	// decompression or provider authentication. TLS still checks the DNS name.
	dl.transport = &http.Transport{
		DialContext:            launcherDialPublic,
		DisableCompression:     true,
		DisableKeepAlives:      true,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    8 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 32 << 10,
	}
	return dl
}

var launcherReservedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var launcherV6Unicast = netip.MustParsePrefix("2000::/3")
var errLauncherDestination = errors.New("image destination unavailable")

// A mixed DNS response is rejected in full. Dial only a verified address,
// never resolve the hostname a second time when opening the connection.
func launcherAddresses(ips []netip.Addr) ([]string, error) {
	if len(ips) == 0 || len(ips) > 64 {
		return nil, errLauncherDestination
	}
	var v4, v6 []string
	for _, ip := range ips {
		if ip.Zone() != "" {
			return nil, errLauncherDestination
		}
		ip = ip.Unmap()
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !launcherV6Unicast.Contains(ip) {
			return nil, errLauncherDestination
		}
		for _, p := range launcherReservedNetworks {
			if p.Contains(ip) {
				return nil, errLauncherDestination
			}
		}
		addr := net.JoinHostPort(ip.String(), "443")
		if ip.Is4() {
			v4 = append(v4, addr)
		} else {
			v6 = append(v6, addr)
		}
	}
	return append(v4, v6...), nil
}

func launcherDialPublic(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port != "443" || network != "tcp" {
		return nil, errLauncherDestination
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil {
		return nil, errLauncherDestination
	}
	addrs, err := launcherAddresses(ips)
	if err != nil {
		return nil, err
	}
	dial := net.Dialer{Timeout: 4 * time.Second}
	for _, addr := range addrs {
		if ctx.Err() != nil {
			break
		}
		if c, err := dial.DialContext(ctx, "tcp", addr); err == nil {
			return c, nil
		}
	}
	return nil, errLauncherDestination
}

func launcherResultHostname(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) < 1 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	lower := strings.ToLower(host)
	for _, suffix := range []string{".local", ".internal", ".localhost", ".arpa", ".onion"} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}

func (dl *launcherResultReader) read(parent context.Context, body []byte) (string, string) {
	if len(body) > 64<<10 {
		return "", "link_envelope_size"
	}
	raw := strings.Trim(gjson.GetBytes(body, "data.0.url").String(), " \r\n\t")
	if len(raw) > 8192 || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "#\\ \r\n\t") {
		return "", "link_invalid"
	}
	// The general URL validator normalizes trailing slashes and escaped paths.
	// Check policy with it, but send the original signed query and escaped path.
	if _, err := urlvalidator.ValidateHTTPSURL(raw, dl.policy); err != nil {
		return "", "link_blocked"
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil || req.URL.User != nil || req.URL.Opaque != "" || !launcherResultHostname(req.URL.Hostname()) ||
		req.URL.Host != req.URL.Hostname() && req.URL.Host != req.URL.Hostname()+":443" {
		return "", "link_invalid"
	}
	req.Header.Set("Accept", "image/png, image/jpeg, image/webp")
	req.Header.Set("Accept-Encoding", "identity")
	select {
	case dl.slots <- struct{}{}:
		defer func() { <-dl.slots }()
	case <-ctx.Done():
		return "", "link_timeout"
	}
	if ctx.Err() != nil {
		return "", "link_timeout"
	}
	resp, err := dl.transport.RoundTrip(req)
	if err != nil {
		return "", "link_transport"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Range") != "" ||
		(resp.Header.Get("Content-Encoding") != "" && !strings.EqualFold(resp.Header.Get("Content-Encoding"), "identity")) {
		return "", "link_status"
	}
	if resp.ContentLength > launcherMaxReferenceBytes {
		return "", "image_too_large"
	}
	img, err := io.ReadAll(io.LimitReader(resp.Body, launcherMaxReferenceBytes+1))
	if err != nil || len(img) == 0 || (resp.ContentLength >= 0 && int64(len(img)) != resp.ContentLength) {
		return "", "link_incomplete"
	}
	if len(img) > launcherMaxReferenceBytes {
		return "", "image_too_large"
	}
	if reason := validateLauncherImageBytes(img, ""); reason != "" {
		return "", reason
	}
	if ctx.Err() != nil {
		return "", "link_timeout"
	}
	return base64.StdEncoding.EncodeToString(img), ""
}
