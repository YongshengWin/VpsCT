package networkconfig

import "errors"

// Bounds of a forward bandwidth ceiling, in bytes per second. The floor keeps
// the token bucket larger than a single packet; the ceiling is 10 GiB/s.
const (
	ForwardRateMin int64 = 16 << 10
	ForwardRateMax int64 = 10 << 30
)

// ForwardLimit is an upper bound on the bandwidth of one forward. Each
// direction has its own bucket shared by all connections of the forward. It
// is enforced by dropping packets above the rate: a ceiling, not a shaper and
// not a guaranteed rate.
type ForwardLimit struct {
	// UpBytesPerSecond bounds packets travelling from clients to the target.
	UpBytesPerSecond int64 `json:"up_bytes_per_second,omitempty"`
	// DownBytesPerSecond bounds packets travelling from the target to clients.
	DownBytesPerSecond int64 `json:"down_bytes_per_second,omitempty"`
}

// Unlimited reports whether neither direction is bounded.
func (l ForwardLimit) Unlimited() bool { return l.UpBytesPerSecond == 0 && l.DownBytesPerSecond == 0 }

func (l ForwardLimit) Validate() error {
	for _, rate := range []int64{l.UpBytesPerSecond, l.DownBytesPerSecond} {
		if rate != 0 && (rate < ForwardRateMin || rate > ForwardRateMax) {
			return errors.New("转发限速须为 0（不限）或 16384–10737418240 字节每秒")
		}
	}
	return nil
}

// ForwardRateBurst is the burst parameter of the nftables byte limit for a
// rate. The kernel's bucket holds one second of the rate plus this burst, so
// the parameter only has to lift the bucket of a slow rate to 256 KiB: an
// aggregated receive buffer of up to 64 KiB must always fit, or it could
// never pass. It is never zero, so the rule does not depend on the default
// of the installed nft.
func ForwardRateBurst(rate int64) int64 {
	if burst := ForwardRateBucketMin - rate; burst > forwardRateBurstMin {
		return burst
	}
	return forwardRateBurstMin
}

// ForwardRateBucket is the depth of the token bucket for a rate: what may
// pass at once after the forward was idle.
func ForwardRateBucket(rate int64) int64 { return rate + ForwardRateBurst(rate) }

// ForwardRateBucketMin is the smallest token bucket of a limited direction.
const ForwardRateBucketMin int64 = 256 << 10

const forwardRateBurstMin int64 = 4 << 10
