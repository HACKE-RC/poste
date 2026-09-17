package account

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestMicrosoftDeviceSignInSurvivesTransientFailures(t *testing.T) {
	for _, failure := range []string{"disconnect", "truncated", "busy"} {
		t.Run(failure, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.ParseForm()
				if r.Form.Get("device_code") != "same-device-code" {
					t.Error("sign-in restarted with a different device code")
				}
				call := calls.Add(1)
				if call == 1 && failure == "disconnect" {
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					conn.Close()
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if call == 1 && failure == "truncated" {
					w.Header().Set("Content-Length", "100")
					fmt.Fprint(w, `{"access_token":`)
					return
				}
				switch call {
				case 1:
					w.WriteHeader(http.StatusServiceUnavailable)
					fmt.Fprint(w, `{"error":"temporarily_unavailable"}`)
				case 2:
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":"authorization_pending"}`)
				default:
					fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","token_type":"Bearer","expires_in":3600}`)
				}
			}))
			defer server.Close()
			login := &MicrosoftLogin{
				config: &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: server.URL, AuthStyle: oauth2.AuthStyleInParams}},
				Code:   &oauth2.DeviceAuthResponse{DeviceCode: "same-device-code", Interval: 1, Expiry: time.Now().Add(time.Minute)},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			token, err := login.deviceToken(ctx)
			if err != nil {
				t.Fatalf("transient failure discarded sign-in: %v", err)
			}
			if token.AccessToken != "access" || calls.Load() != 3 {
				t.Fatal("did not resume the existing sign-in")
			}
		})
	}
}

func TestMicrosoftDeviceSignInStopsOnDenialOrExpiry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"authorization_declined"}`)
	}))
	defer server.Close()
	login := &MicrosoftLogin{
		config: &oauth2.Config{ClientID: "client", Endpoint: oauth2.Endpoint{TokenURL: server.URL, AuthStyle: oauth2.AuthStyleInParams}},
		Code:   &oauth2.DeviceAuthResponse{DeviceCode: "device", Interval: 1, Expiry: time.Now().Add(time.Minute)},
	}
	_, err := login.deviceToken(context.Background())
	var response *oauth2.RetrieveError
	if !errors.As(err, &response) || response.ErrorCode != "authorization_declined" || calls.Load() != 1 {
		t.Fatal("retried a declined sign-in")
	}
	login.Code.Expiry = time.Now().Add(-time.Second)
	if _, err = login.deviceToken(context.Background()); !errors.Is(err, context.DeadlineExceeded) || calls.Load() != 1 {
		t.Fatal("expired sign-in kept polling")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = login.deviceToken(ctx); !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatal("cancelled sign-in kept polling")
	}
}

func TestMicrosoftAuthFailuresRemainDistinctAndPrivate(t *testing.T) {
	for _, test := range []struct {
		err  error
		want string
	}{
		{context.DeadlineExceeded, "timed out"},
		{context.Canceled, "cancelled"},
		{&url.Error{Op: "Post", URL: "https://example.com/private-token", Err: errors.New("private-token")}, "connection failed"},
		{errors.New("oauth2: cannot fetch token: private-token"), "interrupted"},
		{errors.New("oauth2: cannot parse json: private-token"), "unexpected sign-in response"},
		{errors.New("oauth2: server response missing access_token"), "no access token"},
	} {
		message := microsoftAuthError(test.err).Error()
		if !strings.Contains(message, test.want) || strings.Contains(message, "private-token") {
			t.Fatalf("unhelpful or unsafe message: %s", message)
		}
	}
}
