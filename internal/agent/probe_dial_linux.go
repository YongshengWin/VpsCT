package agent

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// probeBindDevice binds the probe socket to the interface the forward's
// direct egress uses, exactly like the core's bind_interface.
func probeBindDevice(name string) (func(network, address string, c syscall.RawConn) error, error) {
	return func(_, _ string, c syscall.RawConn) error {
		var bindErr error
		if err := c.Control(func(fd uintptr) { bindErr = unix.BindToDevice(int(fd), name) }); err != nil {
			return &probeBindError{err}
		}
		if bindErr != nil {
			return &probeBindError{bindErr}
		}
		return nil
	}, nil
}
