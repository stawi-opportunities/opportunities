package config_test

import (
	"testing"

	"github.com/stawi-opportunities/opportunities/apps/ats/config"
)

func TestBillingPartition_FallsBackToTheSenderPartition(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name              string
		cfg               config.Config
		wantTen, wantPart string
	}{
		{"billing set", config.Config{BillingTenantID: "bt", BillingPartitionID: "bp",
			NotificationSenderTenantID: "st", NotificationSenderPartitionID: "sp"}, "bt", "bp"},
		{"sender fallback", config.Config{NotificationSenderTenantID: " st ", NotificationSenderPartitionID: "sp"}, "st", "sp"},
		{"none", config.Config{}, "", ""},
	}
	for _, tc := range cases {
		ten, part := tc.cfg.BillingPartition()
		if ten != tc.wantTen || part != tc.wantPart {
			t.Fatalf("%s: got %q/%q, want %q/%q", tc.name, ten, part, tc.wantTen, tc.wantPart)
		}
	}
}
