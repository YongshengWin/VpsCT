package agentproto

import (
	"errors"
	"math"
	"regexp"
)

// TxQueueReport is an optional, negotiated observation, never a replacement
// for the NIC counters. An empty set means no usable root queues were found.
type TxQueueReport struct {
	Revision int64     `json:"revision"`
	Queues   []TxQueue `json:"queues"`
}

type TxQueue struct {
	InterfaceID string `json:"interface_id"`
	Kind        string `json:"kind"`
	Handle      uint32 `json:"handle"`
	Bytes       int64  `json:"bytes"`
	Packets     int64  `json:"packets"`
	NICBytes    int64  `json:"nic_bytes"`
	NICPackets  int64  `json:"nic_packets"`
}

var queueKind = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)

func (q TxQueue) Valid() bool {
	if !networkIdentity.MatchString(q.InterfaceID) || !queueKind.MatchString(q.Kind) {
		return false
	}
	switch q.Kind {
	case "noqueue", "noop", "ingress", "clsact":
		return false
	}
	for _, v := range []int64{q.Bytes, q.Packets, q.NICBytes, q.NICPackets} {
		if v < 0 || v > math.MaxInt64/4 {
			return false
		}
	}
	return true
}

func (r *TxQueueReport) Validate() error {
	if r == nil {
		return nil
	}
	if r.Revision <= 0 || len(r.Queues) > MaxNetworkInterfaces {
		return errors.New("出站队列版本或数量无效")
	}
	seen := map[string]bool{}
	for _, q := range r.Queues {
		if seen[q.InterfaceID] || !q.Valid() {
			return errors.New("出站队列无效或重复")
		}
		seen[q.InterfaceID] = true
	}
	return nil
}
