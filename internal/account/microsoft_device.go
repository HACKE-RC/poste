package account

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

func (l *MicrosoftLogin) deviceToken(ctx context.Context) (*oauth2.Token, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	if !l.Code.Expiry.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, l.Code.Expiry)
		defer cancel()
	}
	delay := time.Second
	for {
		token, err := l.config.DeviceAccessToken(authContext(ctx), l.Code)
		if err == nil {
			return token, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !retryMicrosoftDevice(err) {
			return nil, err
		}
		wait := delay
		var response *oauth2.RetrieveError
		if errors.As(err, &response) && response.Response != nil {
			if seconds, err := strconv.Atoi(response.Response.Header.Get("Retry-After")); err == nil && seconds > 0 {
				wait = max(wait, time.Duration(min(seconds, 900))*time.Second)
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}

// The OAuth library handles pending approval and slow_down itself, but returns
// on a broken connection or temporary server failure. Resume the same grant so
// an intermittent connection does not discard an approval in progress.
func retryMicrosoftDevice(err error) bool {
	var response *oauth2.RetrieveError
	if errors.As(err, &response) {
		if response.ErrorCode == "temporarily_unavailable" || response.ErrorCode == "server_error" {
			return true
		}
		return response.Response != nil && (response.Response.StatusCode == http.StatusTooManyRequests || response.Response.StatusCode >= 500)
	}
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &certificate) || errors.Is(err, context.Canceled) {
		return false
	}
	var transport *url.Error
	return errors.As(err, &transport) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || strings.HasPrefix(err.Error(), "oauth2: cannot fetch token: ")
}
