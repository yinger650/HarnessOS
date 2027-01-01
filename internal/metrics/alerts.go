package metrics

import (
	"errors"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

// Thresholds are strictly advisory. Zero disables an individual threshold.
type Thresholds struct {
	RssMiB, CpuPct, DataMiB int64
}

func (t Thresholds) Exceeded(sample contracts.Sample, dataBytes *int64) []string {
	var exceeded []string
	if !sample.Stale && sample.RssBytes != nil && t.RssMiB > 0 && *sample.RssBytes > t.RssMiB<<20 {
		exceeded = append(exceeded, "rss")
	}
	if !sample.Stale && sample.CpuPct != nil && t.CpuPct > 0 && *sample.CpuPct > float64(t.CpuPct) {
		exceeded = append(exceeded, "cpu")
	}
	if dataBytes != nil && t.DataMiB > 0 && *dataBytes > t.DataMiB<<20 {
		exceeded = append(exceeded, "data")
	}
	return exceeded
}

// Override is the durable per-service state. OriginalMiB is the manifest value,
// including zero when alerts were disabled, never an earlier temporary value.
type Override struct {
	OriginalMiB int64     `json:"originalMiB"`
	RssMiB      int64     `json:"rssMiB"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

func NewOverride(originalMiB int64, req contracts.Override, now time.Time) (Override, error) {
	const maxMiB = 1048576
	if originalMiB < 0 || originalMiB > maxMiB || req.RssMiB < 1 || req.RssMiB > maxMiB || req.TtlSeconds < 60 || req.TtlSeconds > 86400 {
		return Override{}, errors.New("invalid RSS threshold or alert duration")
	}
	return Override{
		OriginalMiB: originalMiB,
		RssMiB:      req.RssMiB,
		ExpiresAt:   now.UTC().Add(time.Duration(req.TtlSeconds) * time.Second),
	}, nil
}

func (o Override) Expiry() contracts.Expiry {
	return contracts.Expiry{Mode: "alert", ExpiresAt: o.ExpiresAt.Format(time.RFC3339Nano)}
}

// Effective consumes expiry once, even after a restart or a wall clock rollback.
// The service owner must serialize calls, storing the updated state (or deleting
// the override) in the same transaction as the expiry event.
func (o *Override) Effective(now time.Time) (rssMiB int64, expired bool) {
	if o.ExpiresAt.IsZero() {
		return o.OriginalMiB, false
	}
	if now.Before(o.ExpiresAt) {
		return o.RssMiB, false
	}
	o.ExpiresAt = time.Time{}
	o.RssMiB = o.OriginalMiB
	return o.RssMiB, true
}
