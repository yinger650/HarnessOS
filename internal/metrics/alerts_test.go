package metrics

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

func TestOverrideAcrossRestart(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("local", 3600))
	for _, base := range []int64{0, 512} {
		boost, err := NewOverride(base, contracts.Override{RssMiB: 2048, TtlSeconds: 60}, now)
		if err != nil {
			t.Fatal(err)
		}
		if got := boost.Expiry(); got.Mode != "alert" || got.ExpiresAt != "2026-01-02T02:05:05Z" {
			t.Fatal(got)
		}
		restart := func() {
			data, err := json.Marshal(boost)
			if err != nil {
				t.Fatal(err)
			}
			boost = Override{}
			if err := json.Unmarshal(data, &boost); err != nil {
				t.Fatal(err)
			}
		}
		restart()
		cutoff := now.Add(time.Minute)
		if rss, expired := boost.Effective(cutoff.Add(-time.Nanosecond)); expired || rss != 2048 {
			t.Fatal(rss, expired)
		}
		restart()
		if rss, expired := boost.Effective(cutoff); !expired || rss != base {
			t.Fatal(rss, expired)
		}
		if !boost.ExpiresAt.IsZero() || boost.RssMiB != base {
			t.Fatal("expired state still active", boost)
		}
		restart()
		for _, at := range []time.Time{cutoff, now, cutoff.Add(time.Hour)} {
			if rss, expired := boost.Effective(at); expired || rss != base {
				t.Fatal("duplicate expiration", rss, expired)
			}
		}
	}
}

func TestOverrideLimits(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		base, rss, ttl int64
		ok             bool
	}{
		{1, 1, 60, true}, {0, 1048576, 86400, true}, {0, 0, 60, false}, {0, 1048577, 60, false},
		{0, 1, 59, false}, {0, 1, 86401, false}, {-1, 128, 60, false}, {1048577, 128, 60, false},
	} {
		_, err := NewOverride(tc.base, contracts.Override{RssMiB: tc.rss, TtlSeconds: tc.ttl}, now)
		if (err == nil) != tc.ok {
			t.Errorf("%+v err=%v", tc, err)
		}
	}
}

func TestAlerts(t *testing.T) {
	limits := Thresholds{RssMiB: 4, CpuPct: 100, DataMiB: 2}
	rss, cpu, bytes := int64(4<<20), 100.0, int64(2<<20)
	sample := contracts.Sample{RssBytes: &rss, CpuPct: &cpu, Scope: "group"}
	if got := limits.Exceeded(sample, &bytes); len(got) != 0 {
		t.Fatalf("on boundary %v", got)
	}
	rss++
	cpu += 0.1
	bytes++
	if got := limits.Exceeded(sample, &bytes); len(got) != 3 || got[0] != "rss" || got[1] != "cpu" || got[2] != "data" {
		t.Fatal(got)
	}
	sample.Stale = true
	if got := limits.Exceeded(sample, nil); len(got) != 0 {
		t.Fatal("stale", got)
	}
	if got := limits.Exceeded(contracts.Sample{}, nil); len(got) != 0 {
		t.Fatal("missing", got)
	}
	sample.Stale = false
	if got := (Thresholds{}).Exceeded(sample, &bytes); len(got) != 0 {
		t.Fatal("disabled", got)
	}
}
