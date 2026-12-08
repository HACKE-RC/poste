package account

import (
	"context"
	"crypto/subtle"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/oauth2"
)

type oauthCallback struct {
	code string
	err  error
}

type oauthLoopbackConfig struct {
	provider, path, issuer string
	validCode              func(string) bool
}

type oauthLoopback struct {
	oauthLoopbackConfig
	state, verifier string
	ctx             context.Context
	cancel          context.CancelFunc
	server          *http.Server
	listener        net.Listener
	result          chan oauthCallback
	mu              sync.Mutex
	accepted        bool
	completed       atomic.Bool
	closeOnce       sync.Once
}

func newOAuthLoopback(ctx context.Context, cfg oauthLoopbackConfig) (*oauthLoopback, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, "", fmt.Errorf("could not open the local %s sign-in callback", cfg.provider)
	}
	loginCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	l := &oauthLoopback{
		oauthLoopbackConfig: cfg,
		state:               oauth2.GenerateVerifier(),
		verifier:            oauth2.GenerateVerifier(),
		ctx:                 loginCtx,
		cancel:              cancel,
		listener:            listener,
		result:              make(chan oauthCallback, 1),
	}
	l.server = &http.Server{Handler: http.HandlerFunc(l.callback), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	go func() { _ = l.server.Serve(listener) }()
	go func() { <-loginCtx.Done(); l.Close() }()
	return l, "http://" + listener.Addr().String() + cfg.path, nil
}

func (l *oauthLoopback) callback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Connection", "close")
	if r.Method != http.MethodGet || r.URL.Path != l.path || r.URL.RawPath != "" || r.Host != l.listener.Addr().String() || len(r.URL.RawQuery) > 8192 {
		http.Error(w, "Invalid sign-in callback.", http.StatusBadRequest)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(l.state)) != 1 {
		http.Error(w, "Invalid sign-in state. Return to Poste to try again.", http.StatusBadRequest)
		return
	}
	if l.issuer != "" && (len(q["iss"]) != 1 || q.Get("iss") != l.issuer) {
		http.Error(w, "Invalid sign-in state or issuer. Return to Poste to try again.", http.StatusBadRequest)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.accepted || l.ctx.Err() != nil {
		http.Error(w, "This sign-in callback is no longer available.", http.StatusConflict)
		return
	}
	l.accepted = true
	validCode := l.validCode
	if validCode == nil {
		validCode = func(code string) bool { return code != "" }
	}
	result := oauthCallback{}
	switch {
	case len(q["error"]) == 1 && q.Get("error") == "access_denied" && len(q["code"]) == 0:
		result.err = fmt.Errorf("%w: %s sign-in was cancelled or permission was declined", mailbox.ErrAuthentication, l.provider)
	case len(q["error"]) != 0 || len(q["code"]) != 1 || !validCode(q.Get("code")):
		result.err = fmt.Errorf("%w: %s returned an invalid sign-in callback; try again", mailbox.ErrAuthentication, l.provider)
	default:
		result.code = q.Get("code")
	}
	message := l.provider + " sign-in received. You can close this tab and return to Poste.\n"
	w.Header().Set("Content-Length", fmt.Sprint(len(message)))
	_, _ = io.WriteString(w, message)
	if flush, ok := w.(http.Flusher); ok {
		flush.Flush()
	}
	l.result <- result
	_ = l.listener.Close()
}

func (l *oauthLoopback) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() {
		if l.cancel != nil {
			l.cancel()
		}
		if l.server != nil {
			_ = l.server.Close()
		}
		if l.listener != nil {
			_ = l.listener.Close()
		}
	})
}

func (l *oauthLoopback) wait(ctx context.Context) (string, func(), error) {
	if l == nil || !l.completed.CompareAndSwap(false, true) {
		provider := "OAuth"
		if l != nil && l.provider != "" {
			provider = l.provider
		}
		return "", func() {}, fmt.Errorf("%s sign-in is already complete; start a new sign-in", provider)
	}
	var result oauthCallback
	select {
	case <-ctx.Done():
		l.Close()
		return "", func() {}, ctx.Err()
	case <-l.ctx.Done():
		l.Close()
		return "", func() {}, l.ctx.Err()
	case result = <-l.result:
	}
	if result.err != nil {
		l.Close()
		return "", func() {}, result.err
	}
	return result.code, l.Close, nil
}

func (l *oauthLoopback) exchangeContext(ctx context.Context) (context.Context, func()) {
	exchangeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	stop := context.AfterFunc(l.ctx, cancel)
	return exchangeCtx, func() { stop(); cancel() }
}
