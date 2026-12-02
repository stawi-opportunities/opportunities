package main

import (
	"context"
	"errors"
	"testing"

	candidatesconfig "github.com/stawi-opportunities/opportunities/apps/matching/config"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Matching fails like ATS: with a notification endpoint and no sender
// partition, the client is refused (boot is fatal) instead of mailing
// From the platform address.
func TestSetupNotificationClient_RequiresTheSenderPartition(t *testing.T) {
	cases := []struct {
		name              string
		tenant, partition string
	}{
		{"neither", "", ""},
		{"tenant only", "d7gi6lkpf2t67dlsqre0", ""},
		{"partition only", "", "d7gi6lkpf2t67dlsqreg"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := candidatesconfig.CandidatesConfig{
				NotificationServiceURI:        "http://service-notification.test",
				NotificationSenderTenantID:    tc.tenant,
				NotificationSenderPartitionID: tc.partition,
			}
			cli, err := setupNotificationClient(context.Background(), &cfg)
			if !errors.Is(err, notify.ErrSenderPartition) || cli != nil {
				t.Fatalf("cli=%v err=%v, want ErrSenderPartition", cli, err)
			}
		})
	}
}

// The probe and the setup ensure use the same template names.
func TestNotifyTemplatesFromConfig_AppliesOverrides(t *testing.T) {
	cfg := candidatesconfig.CandidatesConfig{MessageTemplateATSInterviewScheduled: "custom.interview"}
	names := notify.RequiredTemplateNamesFor(notifyTemplatesFromConfig(&cfg))
	found := false
	for _, n := range names {
		found = found || n == "custom.interview"
	}
	if !found {
		t.Fatalf("names %v miss the configured interview template", names)
	}
}
