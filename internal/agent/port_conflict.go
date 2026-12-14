package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"ctlvps/internal/agentproto"
	"ctlvps/internal/natconfig"
)

func (a *Agent) detectPortConflicts(ds *agentproto.DesiredState) []agentproto.PortConflict {
	if ds == nil || len(ds.Nodes) == 0 {
		return nil
	}
	procNet := map[string]string{}
	for _, name := range []string{"tcp", "tcp6", "udp", "udp6"} {
		if b, err := os.ReadFile("/proc/net/" + name); err == nil {
			procNet[name] = string(b)
		}
	}
	if len(procNet) == 0 {
		return nil
	}
	managed := managedSocketInodes(a.StateDir)
	return findExternalPortConflicts(ds, procNet, managed)
}

func managedSocketInodes(stateRoot string) map[string]bool {
	inodes := map[string]bool{}
	selfPID := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return inodes
	}
	cleanRoot := filepath.Clean(stateRoot)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid < 1 {
			continue
		}
		owned := pid == selfPID
		if !owned {
			if cg, err := os.ReadFile(fmt.Sprintf("/proc/%d/cgroup", pid)); err == nil && strings.Contains(string(cg), "ctlvps") {
				owned = true
			}
		}
		if !owned && cleanRoot != "" && cleanRoot != "." && cleanRoot != "/" {
			if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil && (exe == cleanRoot || strings.HasPrefix(exe, cleanRoot+string(os.PathSeparator))) {
				owned = true
			}
		}
		if !owned {
			if cmd, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && strings.Contains(string(cmd), "ctlvps") {
				owned = true
			}
		}
		if !owned {
			continue
		}
		fds, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			if target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%s", pid, fd.Name())); err == nil && strings.HasPrefix(target, "socket:[") {
				inodes[strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")] = true
			}
		}
	}
	return inodes
}

func findExternalPortConflicts(ds *agentproto.DesiredState, procNet map[string]string, managedInodes map[string]bool) []agentproto.PortConflict {
	if ds == nil {
		return nil
	}
	remapped := map[int]bool{}
	if ds.NAT != nil {
		if pairs, err := ds.NAT.Expand(); err == nil {
			for _, p := range pairs {
				if p.PublicPort != p.LocalPort {
					remapped[p.PublicPort] = true
				}
			}
		}
	}
	externalTCP := externalBoundPorts(procNet, "tcp", managedInodes)
	externalUDP := externalBoundPorts(procNet, "udp", managedInodes)
	byPort := map[int]string{}
	for _, n := range ds.Nodes {
		if n.Blocked || n.Retired || n.ListenPort < 1 || n.ListenPort > 65535 || remapped[n.ListenPort] {
			continue
		}
		_, networks, err := natconfig.NodePortTransport(n.Protocol, n.Params)
		if err != nil {
			continue
		}
		tcpConflict := slices.Contains(networks, "tcp") && externalTCP[n.ListenPort]
		udpConflict := slices.Contains(networks, "udp") && externalUDP[n.ListenPort]
		var transport string
		switch {
		case tcpConflict && udpConflict:
			transport = "both"
		case tcpConflict:
			transport = "tcp"
		case udpConflict:
			transport = "udp"
		default:
			continue
		}
		if prev, ok := byPort[n.ListenPort]; ok && prev != transport {
			byPort[n.ListenPort] = "both"
		} else {
			byPort[n.ListenPort] = transport
		}
	}
	if len(byPort) == 0 {
		return nil
	}
	ports := make([]int, 0, len(byPort))
	for p := range byPort {
		ports = append(ports, p)
	}
	slices.Sort(ports)
	if len(ports) > 64 {
		ports = ports[:64]
	}
	out := make([]agentproto.PortConflict, 0, len(ports))
	for _, p := range ports {
		out = append(out, agentproto.PortConflict{Port: p, Transport: byPort[p]})
	}
	return out
}

func externalBoundPorts(procNet map[string]string, family string, managedInodes map[string]bool) map[int]bool {
	out := map[int]bool{}
	for _, suffix := range []string{family, family + "6"} {
		raw := procNet[suffix]
		if raw == "" {
			continue
		}
		for _, line := range strings.Split(raw, "\n") {
			f := strings.Fields(line)
			if len(f) < 10 {
				continue
			}
			// TCP: 0A is TCP_LISTEN. UDP: 07 is unconnected bound socket; skip connected client sockets with non-zero remote port.
			if family == "tcp" {
				if f[3] != "0A" {
					continue
				}
			} else {
				_, remPort, ok := strings.Cut(f[2], ":")
				if !ok || remPort != "0000" {
					continue
				}
			}
			_, hexPort, ok := strings.Cut(f[1], ":")
			if !ok {
				continue
			}
			port, err := strconv.ParseUint(hexPort, 16, 16)
			if err != nil || port == 0 {
				continue
			}
			inode := f[9]
			if inode == "" || inode == "0" || managedInodes[inode] {
				continue
			}
			out[int(port)] = true
		}
	}
	return out
}
