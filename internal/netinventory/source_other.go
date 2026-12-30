//go:build !linux

package netinventory

import "ctlvps/internal/agentproto"

func newSource() (func() (reading, error), func() error) {
	return func() (reading, error) { return reading{}, errUnsupported }, func() error { return nil }
}

func TxQueues(*agentproto.NetworkSnapshot) []agentproto.TxQueue { return nil }
