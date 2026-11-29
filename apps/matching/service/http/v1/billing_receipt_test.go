package v1_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type candidatesByID map[string]*domain.CandidateProfile

func (c candidatesByID) GetByID(_ context.Context, id string) (*domain.CandidateProfile, error) {
	return c[id], nil
}

func TestReceiptMailer_PassReceipt(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	cand := &domain.CandidateProfile{ProfileID: "prof_1", CurrentPeriodEnd: &until}
	cand.ID = "cand_1"
	var got notify.Message
	m := &v1.ReceiptMailer{
		Candidates: candidatesByID{"cand_1": cand}, Template: notify.DefaultTemplatePaymentReceipt,
		PublicSiteURL: "https://stawicv.com/",
		Send:          func(_ context.Context, msg notify.Message) error { got = msg; return nil },
	}

	require.NoError(t, m.SendReceipt(context.Background(), billing.Receipt{
		PromptID: "chk_abc", CandidateID: "cand_1", PlanID: "starter",
		AmountCents: 130000, Currency: "KES", PaidAt: time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC),
	}))

	require.Equal(t, "receipt_chk_abc", got.ID, "one notification per payment")
	require.Equal(t, notify.DefaultTemplatePaymentReceipt, got.Template)
	require.Equal(t, "prof_1", got.ProfileID, "mailed to the person's profile")
	require.Equal(t, "Starter pass (1 month)", got.Variables["item_name"])
	require.Equal(t, "1,300", got.Variables["amount"], "whole amounts show no decimals")
	require.Equal(t, "KES", got.Variables["currency"])
	require.Equal(t, "29 November 2026", got.Variables["paid_on"])
	require.Equal(t, "29 December 2026", got.Variables["access_until"])
	require.Equal(t, "chk_abc", got.Variables["reference"])
	require.Equal(t, "https://stawicv.com/dashboard/#billing", got.Variables["dashboard_url"])
}

func TestReceiptMailer_OneTimeProductHasNoAccessUntil(t *testing.T) {
	t.Parallel()
	until := time.Now().Add(24 * time.Hour)
	cand := &domain.CandidateProfile{ProfileID: "prof_2", CurrentPeriodEnd: &until}
	var got notify.Message
	m := &v1.ReceiptMailer{
		Candidates: candidatesByID{"cand_2": cand}, Template: "t",
		Send: func(_ context.Context, msg notify.Message) error { got = msg; return nil },
	}
	require.NoError(t, m.SendReceipt(context.Background(), billing.Receipt{
		PromptID: "chk_ats", CandidateID: "cand_2", PlanID: "ats_report", AmountCents: 200, Currency: "USD", PaidAt: time.Now(),
	}))
	require.Equal(t, "CV ATS Report", got.Variables["item_name"])
	require.Equal(t, "2", got.Variables["amount"])
	require.Equal(t, "", got.Variables["access_until"])
}

func TestFormatMinor(t *testing.T) {
	t.Parallel()
	for in, want := range map[int64]string{0: "0", 5: "0.05", 250: "2.50", 1000: "10", 130000: "1,300", 74000000: "740,000", 123456789: "1,234,567.89"} {
		require.Equal(t, want, v1.FormatMinor(in))
	}
}

func TestReceiptMailer_WithdrawnPlanIsNotNamed(t *testing.T) {
	t.Parallel()
	var got notify.Message
	m := &v1.ReceiptMailer{
		Candidates: candidatesByID{"cand_3": {ProfileID: "prof_3"}}, Template: "t",
		Send: func(_ context.Context, msg notify.Message) error { got = msg; return nil },
	}
	require.NoError(t, m.SendReceipt(context.Background(), billing.Receipt{
		PromptID: "chk_old", CandidateID: "cand_3", PlanID: "managed", AmountCents: 20000, Currency: "USD", PaidAt: time.Now(),
	}))
	require.Equal(t, "Stawi CV pass (1 month)", got.Variables["item_name"], "Managed is not sold; its name is not used")
}
