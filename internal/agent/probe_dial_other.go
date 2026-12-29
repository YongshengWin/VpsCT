//go:build !linux

package agent

import (
	"errors"
	"syscall"
)

// Only Linux agents are supported; elsewhere a path pinned to an interface is
// never probed over another route.
func probeBindDevice(string) (func(network, address string, c syscall.RawConn) error, error) {
	return nil, errors.New("interface binding is only available on Linux")
}
