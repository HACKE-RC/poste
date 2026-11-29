package ui

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"image"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/disintegration/imaging"
	"github.com/hacke-rc/poste/internal/mailbox"
	_ "golang.org/x/image/webp"
)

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
	return mailbox.RemoteImage{URL: raw, ContentType: "image/png", Data: normalized, Saved: time.Now()}, nil
}

// normalizeRemoteImage delegates format decoding, EXIF orientation, resizing,
// and PNG encoding to imaging. DecodeConfig is used only as a cheap allocation
// guard before the framework performs a full decode of untrusted bytes.
func normalizeRemoteImage(data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("unsupported image")
	}
	if cfg.Width <= 2 && cfg.Height <= 2 {
		return nil, fmt.Errorf("tracking pixel blocked")
	}
	if int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return nil, fmt.Errorf("image dimensions are too large")
	}
	decoded, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, fmt.Errorf("unsupported image")
	}
	decoded = imaging.Fit(decoded, 1600, 1600, imaging.Lanczos)
	var output bytes.Buffer
	if err = imaging.Encode(&output, decoded, imaging.PNG); err != nil {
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
	return ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}
