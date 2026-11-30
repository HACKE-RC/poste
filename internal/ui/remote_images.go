package ui

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/disintegration/imaging"
	"github.com/hacke-rc/poste/internal/mailbox"
	_ "golang.org/x/image/webp"
)

var errTrackingPixelBlocked = errors.New("tracking pixel blocked")

var blockedRemotePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// The original HTML view's remote images, fetched by poste itself (see
// html_images.go): at most this many bytes each.
const maxRemoteImageBytes = 5 << 20

func remoteImageURL(raw string) bool {
	if len(raw) == 0 || len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

func count(n int, one, many string) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// statusCounts joins the parts of a status that have something to say.
func statusCounts(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func fetchRemoteImage(ctx context.Context, client *http.Client, raw string) (mailbox.RemoteImage, error) {
	if !remoteImageURL(raw) {
		return mailbox.RemoteImage{}, fmt.Errorf("unsupported image URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif")
	req.Header.Set("User-Agent", "Poste/remote-image")
	response, err := client.Do(req)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return mailbox.RemoteImage{}, fmt.Errorf("image returned %s", response.Status)
	}
	if response.ContentLength > maxRemoteImageBytes {
		return mailbox.RemoteImage{}, fmt.Errorf("image exceeds 5 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRemoteImageBytes+1))
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	if len(data) == 0 || len(data) > maxRemoteImageBytes {
		return mailbox.RemoteImage{}, fmt.Errorf("image exceeds 5 MiB")
	}
	normalized, err := normalizeRemoteImage(data)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	return mailbox.RemoteImage{URL: raw, ContentType: http.DetectContentType(normalized), Data: normalized, Saved: time.Now()}, nil
}

// normalizeRemoteImage decodes and auto-orients once, then encodes directly for
// the HTML preview: JPEG photos or lossless PNG for other source formats.
// DecodeConfig guards allocations before decoding untrusted bytes.
func normalizeRemoteImage(data []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("unsupported image")
	}
	if cfg.Width <= 2 && cfg.Height <= 2 {
		return nil, errTrackingPixelBlocked
	}
	if int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return nil, fmt.Errorf("image dimensions are too large")
	}
	decoded, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, fmt.Errorf("unsupported image")
	}
	// Match both the remote-image and preview bounds in a single resize.
	decoded = fastFitImage(decoded, htmlImagePixels, 1600)
	var output bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&output, decoded, &jpeg.Options{Quality: 85})
	} else {
		err = encodeFastPNG(&output, decoded)
	}
	if err != nil {
		return nil, fmt.Errorf("could not normalize image")
	}
	if output.Len() > maxRemoteImageBytes {
		return nil, fmt.Errorf("normalized image exceeds 5 MiB")
	}
	return output.Bytes(), nil
}

func remoteImageClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}
	transport := &http.Transport{
		Proxy:               nil,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 8 * time.Second,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if port != "443" {
				return nil, fmt.Errorf("non-standard image port blocked")
			}
			if strings.EqualFold(host, "localhost") {
				return nil, fmt.Errorf("private image host blocked")
			}
			resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(resolved) == 0 {
				return nil, fmt.Errorf("image host lookup failed")
			}
			for _, candidate := range resolved {
				if unsafeRemoteIP(candidate.IP) {
					return nil, fmt.Errorf("private image host blocked")
				}
			}
			var lastErr error
			for _, candidate := range resolved {
				connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
				if dialErr == nil {
					return connection, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			req.Header.Del("Referer")
			if len(via) >= 3 || !remoteImageURL(req.URL.String()) {
				return fmt.Errorf("unsafe image redirect blocked")
			}
			return nil
		},
	}
}

func unsafeRemoteIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() || addr.IsMulticast() {
		return true
	}
	for _, prefix := range blockedRemotePrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
