package agentcap

import (
	"net/http"
	"strconv"
	"strings"
)

// Desired is the view of a desired state the registry needs. It is
// implemented by *agentproto.DesiredState.
type Desired interface {
	// CapabilityVersion returns the version of the named capability the
	// payload itself needs from the agent applying it, zero when it does not
	// use the capability.
	CapabilityVersion(name string) int
}

// Requirement is one capability a server needs from its agent.
type Requirement struct {
	Capability *Capability
	Version    int
}

// Requirements lists what a server needs, in registry order.
type Requirements []Requirement

// Required combines the desired state with the controller's persisted
// floors, keyed by capability name. Floors of capabilities which keep none
// are ignored. Either argument may be nil.
func Required(d Desired, floors map[string]int) Requirements {
	version := map[*Capability]int{}
	for _, c := range registry {
		if d != nil {
			version[c] = d.CapabilityVersion(c.Name)
		}
		if c.Floor {
			version[c] = max(version[c], floors[c.Name])
		}
	}
	for _, c := range registry {
		if version[c] > 0 {
			for _, implied := range c.Implies {
				version[implied] = max(version[implied], implied.Version)
			}
		}
	}
	var out Requirements
	for _, c := range registry {
		if version[c] > 0 {
			out = append(out, Requirement{Capability: c, Version: version[c]})
		}
	}
	return out
}

// Version returns the required version of c, zero when it is not required.
func (r Requirements) Version(c *Capability) int {
	for _, need := range r {
		if need.Capability == c {
			return need.Version
		}
	}
	return 0
}

// Supported answers which version of a capability an agent implements: zero
// when it does not implement it, negative when its declaration is unusable.
// known is false when the source says nothing about the capability.
type Supported func(*Capability) (version int, known bool)

// SupportedByHeaders reads the declarations of an agent request. Only the
// canonical decimal form counts, as the controller always compared strings.
func SupportedByHeaders(h http.Header) Supported {
	return func(c *Capability) (int, bool) {
		if c.Header == "" {
			return 0, false
		}
		value := h.Get(c.Header)
		if value == "" {
			return 0, true
		}
		version, err := strconv.Atoi(value)
		if err != nil || version < 1 || strconv.Itoa(version) != value {
			return -1, true
		}
		return version, true
	}
}

// SupportedByDiagnostics reads the versions an agent reported in a pointer to
// its heartbeat diagnostics. Capabilities which are not reported there
// (NetworkIngress) are unknown.
func SupportedByDiagnostics(diagnostics any) Supported {
	return func(c *Capability) (int, bool) {
		if p := Field(diagnostics, c.Diagnostics); p != nil {
			return *p, true
		}
		return 0, false
	}
}

// SupportedByRelease answers for the agent of a tagged release on a platform
// implementing every capability, from the Since declarations. It reports
// false for a version it cannot order, such as a development build.
// Pre-releases order before their release, so a pre-release of the version
// introducing a capability reads as lacking it.
func SupportedByRelease(version string) (Supported, bool) {
	agent, ok := parseRelease(version)
	if !ok {
		return nil, false
	}
	return func(c *Capability) (int, bool) {
		since, ok := parseRelease(c.Since)
		if !ok {
			return 0, false
		}
		if agent.before(since) {
			return 0, true
		}
		return c.Version, true
	}, true
}

// Lack is a required capability an agent does not provide.
type Lack struct {
	// Name and Label identify the capability.
	Name, Label string
	// Code and Hint are the refusal the agent receives on desired-state
	// delivery; empty for capabilities which are not enforced there.
	Code, Hint string
	// Required is the version the server needs; Supported what the agent has.
	Required, Supported int
	// Since is the first agent release implementing the current version.
	Since string
}

// Lacking returns, in registry order, the requirements the agent is known
// not to meet. A capability is met only at exactly the required version, as
// on desired-state delivery.
func (r Requirements) Lacking(agent Supported) []Lack {
	var out []Lack
	for _, need := range r {
		c := need.Capability
		if have, known := agent(c); known && have != need.Version {
			out = append(out, Lack{Name: c.Name, Label: c.Label, Code: c.GateCode, Hint: c.Hints.Gate, Required: need.Version, Supported: have, Since: c.Since})
		}
	}
	return out
}

type release struct {
	core [3]int
	pre  bool
}

func (a release) before(b release) bool {
	for i := range a.core {
		if a.core[i] != b.core[i] {
			return a.core[i] < b.core[i]
		}
	}
	return a.pre && !b.pre
}

func parseRelease(version string) (release, bool) {
	var out release
	version = strings.TrimPrefix(version, "v")
	if i := strings.IndexByte(version, '+'); i >= 0 {
		version = version[:i]
	}
	version, _, out.pre = strings.Cut(version, "-")
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || strconv.Itoa(n) != part {
			return out, false
		}
		out.core[i] = n
	}
	return out, true
}
