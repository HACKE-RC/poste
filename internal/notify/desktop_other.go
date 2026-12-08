//go:build !linux && !darwin && !js

package notify

import (
	"context"
	"errors"
)

var errUnsupportedDesktop = errors.New("desktop notifications are not supported on this platform")

func Deliver(context.Context, Notification) error { return errUnsupportedDesktop }

func Listen(context.Context, string) error { return errUnsupportedDesktop }
