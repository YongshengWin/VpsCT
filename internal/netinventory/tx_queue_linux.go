//go:build linux

package netinventory

import (
	"ctlvps/internal/agentproto"

	"golang.org/x/sys/unix"
)

// Read only the root of each qdisc tree. In particular, mq and its leaves
// account for the same traffic. Never create a queue or change offloads.
func parseRootQueue(data []byte) (int, agentproto.TxQueue, bool) {
	var q agentproto.TxQueue
	// struct tcmsg, tcm_parent == TC_H_ROOT
	if len(data) < 20 || native.Uint32(data[12:]) != 0xffffffff {
		return 0, q, false
	}
	a, err := attrs(data[20:])
	if err != nil || len(a[unix.TCA_STAB]) != 0 {
		return 0, q, false
	}
	q.Kind = cstring(a[unix.TCA_KIND])
	q.Handle = native.Uint32(data[8:])
	// include/uapi/linux/gen_stats.h, gnet_stats_basic and optional TCA_STATS_PKT64.
	const basic, packets64 = 1, 8
	stats, err := attrs(a[unix.TCA_STATS2])
	if err != nil || len(stats[basic]) < 12 {
		return 0, q, false
	}
	q.Bytes = int64(native.Uint64(stats[basic]))
	q.Packets = int64(native.Uint32(stats[basic][8:]))
	if b, ok := stats[packets64]; ok {
		if len(b) != 8 {
			return 0, q, false
		}
		q.Packets = int64(native.Uint64(b))
	}
	return u32(data[4:]), q, true
}

// TxQueues pairs adjacent, bounded rtnetlink dumps. A fresh NIC dump avoids
// counting bytes sent while the normal network registry was being persisted.
func TxQueues(s *agentproto.NetworkSnapshot) []agentproto.TxQueue {
	if s == nil || len(s.Interfaces) == 0 {
		return nil
	}
	queues, err := dump(unix.RTM_GETQDISC, 20)
	if err != nil {
		return nil
	}
	links, err := dump(unix.RTM_GETLINK, 16)
	if err != nil {
		return nil
	}
	roots := map[int]agentproto.TxQueue{}
	for _, m := range queues {
		if m.Header.Type != unix.RTM_NEWQDISC {
			continue
		}
		if index, q, ok := parseRootQueue(m.Data); ok {
			if _, duplicate := roots[index]; duplicate {
				return nil
			}
			roots[index] = q
		}
	}
	byIndex := map[int]agentproto.NetworkInterface{}
	for _, n := range s.Interfaces {
		if n.CountersValid {
			byIndex[n.Index] = n
		}
	}
	out := []agentproto.TxQueue{}
	for _, m := range links {
		if m.Header.Type != unix.RTM_NEWLINK || len(m.Data) < 16 {
			continue
		}
		index := u32(m.Data[4:])
		n, found := byIndex[index]
		q, ok := roots[index]
		if !found || !ok {
			continue
		}
		a, err := attrs(m.Data[16:])
		b := a[unix.IFLA_STATS64]
		if err != nil || len(b) < 32 || cstring(a[unix.IFLA_IFNAME]) != n.Name {
			continue
		}
		q.InterfaceID = n.ID
		q.NICPackets = int64(native.Uint64(b[8:]))
		q.NICBytes = int64(native.Uint64(b[24:]))
		if q.Valid() && q.NICBytes >= n.Tx {
			out = append(out, q)
		}
		delete(roots, index)
	}
	return out
}
