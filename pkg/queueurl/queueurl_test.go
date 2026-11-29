package queueurl_test

import (
	"context"
	"strings"
	"testing"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/queueurl"
)

func TestValidatePublisher(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr string
	}{
		{name: "mem", url: "mem://svc.opportunities.matching.deadletter"},
		{name: "core nats without jetstream", url: "nats://user:pw@nats:4222/svc.x"},
		{name: "jetstream with stream params", url: "nats://nats:4222/svc.x?jetstream=true&stream_name=svc_x&stream_subjects=svc.x"},
		{name: "jetstream without stream name", url: "nats://nats:4222/svc.x?jetstream=true", wantErr: "stream_name"},
		{name: "jetstream without subjects", url: "nats://nats:4222/svc.x?jetstream=true&stream_name=svc_x", wantErr: "stream_subjects"},
		{name: "gcp pubsub", url: "gcppubsub://project/topic"},
		{name: "empty", url: "", wantErr: "empty"},
		{name: "unparseable", url: "nats://%zz", wantErr: "not a valid URL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := queueurl.ValidatePublisher("ref", tc.url)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
			require.ErrorContains(t, err, "ref")
			require.NotContains(t, err.Error(), "pw", "credentials must not leak into the error")
		})
	}
}

func TestRegisterPublisher_InvalidURLFailsServiceStart(t *testing.T) {
	ctx, svc := frame.NewServiceWithContext(context.Background(),
		frame.WithName("queueurl-test"),
		frametests.WithNoopDriver(),
		queueurl.RegisterPublisher("fanout", "nats://127.0.0.1:1/svc.x?jetstream=true"),
	)
	defer svc.Stop(ctx)

	err := svc.Run(ctx, "")

	require.ErrorContains(t, err, "stream_name")
}

func TestValidatePublisher_ParseErrorDoesNotLeakPassword(t *testing.T) {
	for _, raw := range []string{
		"nats://user:pa/ss@nats:4222/subj",
		"nats://user:p%zzss@nats:4222/subj",
		"nats://user:pa ss@nats:4222/subj",
	} {
		t.Run(raw, func(t *testing.T) {
			err := queueurl.ValidatePublisher("ref", raw)
			if err == nil {
				t.Skip("parses; nothing to leak in an error")
			}
			for _, frag := range []string{"pa/ss", "pa", "ss@", "zzss", "pa ss"} {
				if strings.Contains(err.Error(), frag) {
					t.Fatalf("error %q leaks %q", err, frag)
				}
			}
		})
	}
}
