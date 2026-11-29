package notify

import (
	"context"
	"errors"
)

// The browser demo has no desktop notification server to reach.
var errNoDesktop = errors.New("desktop notifications are not available in the browser")

func Deliver(context.Context, Notification) error { return errNoDesktop }

func Listen(context.Context, string) error { return errNoDesktop }
