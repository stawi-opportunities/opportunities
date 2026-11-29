package config

import "testing"

// The run lease must outlast a slice (plus one fetch of slack), or the
// watchdog takes a run away from a live, slow pod mid-slice.
func TestEffectiveRunLeaseTTLSec_NeverBelowTheSlice(t *testing.T) {
	cases := []struct {
		lease, slice, want int
		clamped            bool
	}{
		{lease: 300, slice: 120, want: 300},
		{lease: 300, slice: 600, want: 600 + leaseSliceMarginSec, clamped: true},
		{lease: 0, slice: 120, want: 120 + leaseSliceMarginSec, clamped: true},
		{lease: 900, slice: 600, want: 900},
	}
	for _, tc := range cases {
		c := CrawlerConfig{CrawlRunLeaseTTLSec: tc.lease, CrawlSliceMaxSeconds: tc.slice}
		got, clamped := c.EffectiveRunLeaseTTLSec()
		if got != tc.want || clamped != tc.clamped {
			t.Fatalf("lease %d slice %d: got %d clamped=%v, want %d clamped=%v", tc.lease, tc.slice, got, clamped, tc.want, tc.clamped)
		}
	}
}
