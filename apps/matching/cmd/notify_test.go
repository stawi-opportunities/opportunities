package main

import (
	"context"
	"errors"
	"testing"

	fconfig "github.com/pitabwire/frame/v3/config"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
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

// The setup Job's sync saves the ATS app's job posting messages under the
// names the ATS sends them by: the matching and ATS configs read the same
// env variables with the same defaults, and the sync covers each name in
// English (and the intake replies in Swahili).
func TestSetupSync_IncludesTheATSJobPostingTemplates(t *testing.T) {
	cfg, err := fconfig.FromEnv[candidatesconfig.CandidatesConfig]()
	if err != nil {
		t.Fatalf("matching config: %v", err)
	}
	atsCfg, err := fconfig.FromEnv[atsconfig.Config]()
	if err != nil {
		t.Fatalf("ats config: %v", err)
	}
	pairs := []struct{ matching, ats string }{
		{cfg.MessageTemplatePostIntakeLink, atsCfg.MessageTemplatePostIntakeLink},
		{cfg.MessageTemplatePostIntakeHelp, atsCfg.MessageTemplatePostIntakeHelp},
		{cfg.MessageTemplatePostIntakePay, atsCfg.MessageTemplatePostIntakePay},
		{cfg.MessageTemplatePostExpiring, atsCfg.MessageTemplatePostExpiring},
	}
	for _, p := range pairs {
		if p.matching == "" || p.matching != p.ats {
			t.Fatalf("matching syncs %q but the ATS sends %q", p.matching, p.ats)
		}
	}

	synced := map[string]bool{}
	for _, d := range notify.SyncCatalog(notifyTemplatesFromConfig(&cfg)) {
		synced[d.Name+"/"+d.LanguageCode] = true
	}
	for _, want := range []string{
		atsCfg.MessageTemplatePostIntakeLink + "/en", atsCfg.MessageTemplatePostIntakeLink + "/sw",
		atsCfg.MessageTemplatePostIntakeHelp + "/en", atsCfg.MessageTemplatePostIntakeHelp + "/sw",
		atsCfg.MessageTemplatePostIntakePay + "/en", atsCfg.MessageTemplatePostExpiring + "/en",
	} {
		if !synced[want] {
			t.Errorf("the setup sync misses %s", want)
		}
	}

	t.Setenv("MESSAGE_TEMPLATE_POST_INTAKE_HELP", "custom.help")
	cfg, err = fconfig.FromEnv[candidatesconfig.CandidatesConfig]()
	if err != nil {
		t.Fatalf("matching config: %v", err)
	}
	for _, d := range notify.SyncCatalog(notifyTemplatesFromConfig(&cfg)) {
		if d.Name == "custom.help" && d.LanguageCode == "en" {
			return
		}
	}
	t.Fatal("an overridden intake template name is not synced")
}
