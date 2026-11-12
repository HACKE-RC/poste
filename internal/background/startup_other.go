//go:build !linux

package background

import (
	"context"
	"net"
)

// Platforms without the broker's peer-credential and private-socket guarantees
// keep the existing direct-provider startup rather than exposing a weaker IPC.
func startupSocketPath(bool) (string, error) { return "", errStartupUnavailable }
func startStartupBroker(context.Context) (*startupBroker, error) {
	return nil, errStartupUnavailable
}
func startupPeerAllowed(net.Conn) bool { return false }
