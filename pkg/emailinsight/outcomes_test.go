package emailinsight

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

func TestSignalOutcomeForMapsOnlyOutcomeKinds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		kind        string
		override    string
		wantOutcome applications.Outcome
		wantType    applications.OutcomeEventType
		wantOK      bool
	}{
		{"interview invite", KindInterviewInvite, "", applications.OutcomeInterview, applications.OutcomeEventInterview, true},
		{"interview change", KindInterviewChange, "", applications.OutcomeInterview, applications.OutcomeEventInterview, true},
		{"interview cancel records cancellation", KindInterviewCancel, "", applications.OutcomeInterviewCancelled, applications.OutcomeEventInterviewCancelled, true},
		{"offer", KindOffer, "", applications.OutcomeOffer, applications.OutcomeEventOffer, true},
		{"rejection", KindRejection, "", applications.OutcomeNotSelected, applications.OutcomeEventOutcome, true},
		{"screening is not a ledger outcome", KindScreening, "", "", "", false},
		{"acknowledgement is not a ledger outcome", KindAcknowledgement, "", "", "", false},
		{"unrelated is ignored", KindUnrelated, "", "", "", false},
		{"candidate override offer", KindScreening, "offer", applications.OutcomeOffer, applications.OutcomeEventOffer, true},
		{"candidate override rejection", KindOffer, "rejected", applications.OutcomeNotSelected, applications.OutcomeEventOutcome, true},
		{"candidate override interview", KindRejection, "interview", applications.OutcomeInterview, applications.OutcomeEventInterview, true},
		{"candidate override invalid", KindInterviewInvite, "unknown", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sig := &Signal{SignalKind: tc.kind}
			outcome, eventType, ok := signalOutcomeFor(sig, tc.override)
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.wantOutcome, outcome)
			require.Equal(t, tc.wantType, eventType)
		})
	}
}

func TestEmailSignalDedupeKeyStablePerSignalAndEvidenceLevel(t *testing.T) {
	t.Parallel()
	sig := &Signal{ID: "sig-1", ConnectionID: "conn-1", MailboxMessageID: "msg-1"}
	detected := emailSignalDedupeKey(sig, applications.VerificationEmailDetected)
	confirmed := emailSignalDedupeKey(sig, applications.VerificationEmailConfirmed)
	require.Equal(t, "email_signal:conn-1:msg-1:detected", detected)
	require.Equal(t, "email_signal:conn-1:msg-1:confirmed", confirmed)
	require.NotEqual(t, detected, confirmed)
	require.Equal(t, detected, emailSignalDedupeKey(&Signal{ID: "other", ConnectionID: "conn-1", MailboxMessageID: "msg-1"},
		applications.VerificationEmailDetected), "connection and message id keep the key stable")

	fallback := emailSignalDedupeKey(&Signal{ID: "sig-only"}, applications.VerificationEmailDetected)
	require.Equal(t, "email_signal:sig-only:detected", fallback)

	correctedOffer := emailSignalCorrectionDedupeKey(&Signal{ID: "sig-1", ConnectionID: "conn-1", MailboxMessageID: "msg-1"}, applications.SeekerOffer)
	require.Equal(t, "email_signal:conn-1:msg-1:corrected:offer", correctedOffer)
	require.NotEqual(t, correctedOffer, emailSignalCorrectionDedupeKey(&Signal{ID: "sig-1", ConnectionID: "conn-1", MailboxMessageID: "msg-1"}, applications.SeekerInterview))
	require.NotEqual(t, correctedOffer, confirmed)
}
