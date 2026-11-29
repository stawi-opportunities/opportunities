package main

import (
	"context"
	"errors"
	"testing"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// With a notification endpoint the sender partition is required, so the
// interview email can never go out From the platform address again.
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
			cfg := atsconfig.Config{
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

func TestSetupNotificationClient_NoEndpointNoClient(t *testing.T) {
	cli, err := setupNotificationClient(context.Background(), &atsconfig.Config{})
	if err != nil || cli != nil {
		t.Fatalf("cli=%v err=%v, want nil, nil", cli, err)
	}
}
