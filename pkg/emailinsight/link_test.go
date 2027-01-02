package emailinsight

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testLinkApp(id, opp, title, employer string, appliedAt time.Time) CandidateApplication {
	return CandidateApplication{
		ApplicationID: id, OpportunityID: opp, Title: title, Employer: employer, AppliedAt: appliedAt,
	}
}

func TestResolveApplicationLink_DeterministicPatterns(t *testing.T) {
	t.Parallel()
	applied := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	receivedAfter := applied.Add(48 * time.Hour)
	receivedBefore := applied.Add(-24 * time.Hour)
	backend := testLinkApp("app-backend", "opp-backend", "Backend Engineer", "Acme Ltd", applied)
	analyst := testLinkApp("app-analyst", "opp-analyst", "Data Analyst", "Beta Corp", applied)

	cases := []struct {
		name           string
		in             LinkInput
		wantApp        string
		wantOpp        string
		wantMethod     string
		wantUnlinked   string
		wantConfidence float64
		evidence       map[string]any
	}{
		{
			name: "sender domain match by employer registrable domain",
			in: LinkInput{
				Applications: []CandidateApplication{backend},
				SenderDomain: "acme.test",
				Subject:      "Your application update",
				ReceivedAt:   receivedAfter,
			},
			wantApp: "app-backend", wantOpp: "opp-backend", wantMethod: LinkMethodSenderDomain, wantConfidence: 0.60,
			evidence: map[string]any{"sender_domain_match": true, "timing": "after"},
		},
		{
			name: "sender domain match by application job URL domain",
			in: LinkInput{
				Applications: []CandidateApplication{{
					ApplicationID: "app-url", OpportunityID: "opp-url", Title: "Nurse", Employer: "Afya Health",
					JobURL: "https://careers.afya.co.ke/jobs/1", AppliedAt: applied,
				}},
				SenderDomain: "afya.co.ke",
				Subject:      "Your application update",
				ReceivedAt:   receivedAfter,
			},
			wantApp: "app-url", wantOpp: "opp-url", wantMethod: LinkMethodSenderDomain, wantConfidence: 0.60,
			evidence: map[string]any{"sender_domain_match": true},
		},
		{
			name: "thread continuity links to earlier application even without other evidence",
			in: LinkInput{
				Applications:             []CandidateApplication{backend, analyst},
				ThreadID:                 "thread-1",
				ThreadLinkedApplications: []string{"app-analyst"},
				SenderDomain:             "unknown.test",
				Subject:                  "Update",
				ReceivedAt:               receivedAfter,
			},
			wantApp: "app-analyst", wantOpp: "opp-analyst", wantMethod: LinkMethodThread, wantConfidence: 0.95,
			evidence: map[string]any{"thread_continuity": true},
		},
		{
			name: "thread continuity overrides a different LLM suggestion",
			in: LinkInput{
				Applications:             []CandidateApplication{backend, analyst},
				ThreadID:                 "thread-1",
				ThreadLinkedApplications: []string{"app-analyst"},
				LLMApplicationID:         "app-backend",
				SenderDomain:             "acme.test",
				EmailRole:                "Backend Engineer",
				ReceivedAt:               receivedAfter,
			},
			wantApp: "app-analyst", wantOpp: "opp-analyst", wantMethod: LinkMethodThread,
			evidence: map[string]any{"thread_continuity": true, "llm_suggestion_overridden": true},
		},
		{
			name: "role title similarity links when unique",
			in: LinkInput{
				Applications: []CandidateApplication{backend, analyst},
				SenderDomain: "unknown.test",
				Subject:      "Interview invitation - Senior Backend Engineer",
				ReceivedAt:   receivedAfter,
			},
			wantApp: "app-backend", wantOpp: "opp-backend", wantMethod: LinkMethodRoleTitle,
			evidence: map[string]any{"role_similarity": 0.9, "sender_domain_match": false},
		},
		{
			name: "email before application fails closed",
			in: LinkInput{
				Applications: []CandidateApplication{backend},
				SenderDomain: "acme.test",
				EmailRole:    "Backend Engineer",
				ReceivedAt:   receivedBefore,
			},
			wantUnlinked: "before_application",
			evidence:     map[string]any{"timing": "before", "unlinked_reason": "before_application"},
		},
		{
			name: "same evidence after application links",
			in: LinkInput{
				Applications: []CandidateApplication{backend},
				SenderDomain: "acme.test",
				EmailRole:    "Backend Engineer",
				ReceivedAt:   receivedAfter,
			},
			wantApp: "app-backend", wantOpp: "opp-backend", wantMethod: LinkMethodSenderDomain,
			evidence: map[string]any{"timing": "after", "timing_after_application": true},
		},
		{
			name: "ambiguous multiple applications fails closed",
			in: LinkInput{
				Applications: []CandidateApplication{
					testLinkApp("app-1", "opp-1", "Backend Engineer", "Acme Ltd", applied),
					testLinkApp("app-2", "opp-2", "Backend Engineer", "Acme Ltd", applied),
				},
				SenderDomain: "acme.test",
				EmailRole:    "Backend Engineer",
				ReceivedAt:   receivedAfter,
			},
			wantUnlinked: "ambiguous_multiple_applications",
			evidence:     map[string]any{"ambiguous": true, "eligible_applications": 2},
		},
		{
			name: "same employer different role resolves to unique role match",
			in: LinkInput{
				Applications: []CandidateApplication{
					testLinkApp("app-1", "opp-1", "Backend Engineer", "Acme Ltd", applied),
					testLinkApp("app-2", "opp-2", "Data Analyst", "Acme Ltd", applied),
				},
				SenderDomain: "acme.test",
				EmailRole:    "Data Analyst",
				ReceivedAt:   receivedAfter,
			},
			wantApp: "app-2", wantOpp: "opp-2", wantMethod: LinkMethodSenderDomain,
			evidence: map[string]any{"ambiguous": false, "eligible_applications": 2},
		},
		{
			name: "spoofed lookalike domain fails closed",
			in: LinkInput{
				Applications:  []CandidateApplication{backend},
				SenderDomain:  "acme-jobs.evil.test",
				EmailEmployer: "Acme Ltd",
				Subject:       "Your application update",
				ReceivedAt:    receivedAfter,
			},
			wantUnlinked: "insufficient_deterministic_evidence",
			evidence:     map[string]any{"sender_domain_match": false, "timing": "after"},
		},
		{
			name: "subdomain spoof under unrelated root fails closed",
			in: LinkInput{
				Applications:  []CandidateApplication{backend},
				SenderDomain:  "acme.evil.test",
				EmailEmployer: "Acme Ltd",
				Subject:       "Your application update",
				ReceivedAt:    receivedAfter,
			},
			wantUnlinked: "insufficient_deterministic_evidence",
			evidence:     map[string]any{"sender_domain_match": false},
		},
		{
			name: "free mailbox sender never matches employer",
			in: LinkInput{
				Applications:  []CandidateApplication{backend},
				SenderDomain:  "gmail.com",
				EmailEmployer: "Acme Ltd",
				Subject:       "Your application update",
				ReceivedAt:    receivedAfter,
			},
			wantUnlinked: "insufficient_deterministic_evidence",
			evidence:     map[string]any{"sender_domain_match": false},
		},
		{
			name: "known ATS domain does not identify an employer by itself",
			in: LinkInput{
				Applications:  []CandidateApplication{backend},
				SenderDomain:  "myworkdayjobs.com",
				EmailEmployer: "Acme Ltd",
				Subject:       "Your application update",
				ReceivedAt:    receivedAfter,
			},
			wantUnlinked: "insufficient_deterministic_evidence",
			evidence:     map[string]any{"sender_domain_match": false},
		},
		{
			name: "LLM guess with no deterministic evidence is not linked",
			in: LinkInput{
				Applications:     []CandidateApplication{backend},
				LLMApplicationID: "app-backend",
				Subject:          "Update",
				ReceivedAt:       receivedAfter,
			},
			wantUnlinked: "insufficient_deterministic_evidence",
			evidence:     map[string]any{"llm_suggestion_valid": true, "llm_suggestion_ignored": true},
		},
		{
			name: "invalid LLM application id is rejected and not guessed",
			in: LinkInput{
				Applications:     []CandidateApplication{backend},
				LLMApplicationID: "app-ghost",
				SenderDomain:     "acme.test",
				Subject:          "Update",
				ReceivedAt:       receivedAfter,
			},
			wantApp: "app-backend", wantOpp: "opp-backend", wantMethod: LinkMethodSenderDomain,
			evidence: map[string]any{"llm_suggestion_valid": false, "llm_suggestion_rejected": true},
		},
		{
			name: "LLM wrong suggestion is overridden by deterministic link",
			in: LinkInput{
				Applications:     []CandidateApplication{backend, analyst},
				LLMApplicationID: "app-analyst",
				SenderDomain:     "acme.test",
				EmailRole:        "Backend Engineer",
				ReceivedAt:       receivedAfter,
			},
			wantApp: "app-backend", wantOpp: "opp-backend", wantMethod: LinkMethodSenderDomain,
			evidence: map[string]any{"llm_suggestion_valid": true, "llm_suggestion_overridden": true},
		},
		{
			name: "conflicting thread links fail closed",
			in: LinkInput{
				Applications:             []CandidateApplication{backend, analyst},
				ThreadLinkedApplications: []string{"app-backend", "app-analyst"},
				SenderDomain:             "acme.test",
				ReceivedAt:               receivedAfter,
			},
			wantUnlinked: "ambiguous_thread_links",
			evidence:     map[string]any{"ambiguous": true, "thread_ambiguous": true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveApplicationLink(tc.in)
			require.Equal(t, tc.wantApp, got.ApplicationID)
			require.Equal(t, tc.wantOpp, got.OpportunityID)
			require.Equal(t, tc.wantMethod, got.Method)
			if tc.wantUnlinked != "" {
				require.Zero(t, got.Confidence)
				require.Equal(t, tc.wantUnlinked, got.Evidence["unlinked_reason"])
			} else if tc.wantConfidence > 0 {
				require.InDelta(t, tc.wantConfidence, got.Confidence, 0.0001)
			} else {
				require.GreaterOrEqual(t, got.Confidence, 0.5)
			}
			for key, want := range tc.evidence {
				require.Equal(t, want, got.Evidence[key], key)
			}
			var decoded map[string]any
			require.NoError(t, json.Unmarshal([]byte(got.EvidenceJSON), &decoded))
			require.NotContains(t, got.EvidenceJSON, "@", "link evidence must never store a raw sender address")
			require.NotContains(t, got.EvidenceJSON, "SECRET_BODY", "link evidence must never store message bodies")
		})
	}
}

func TestTitleSimilarityAndDomainSafety(t *testing.T) {
	t.Parallel()
	require.InDelta(t, 1.0, titleSimilarity("Interview invitation - Backend Engineer", "Backend Engineer"), 0.0001)
	require.InDelta(t, 1.0, titleSimilarity("Offer for Data Analyst", "Data Analyst"), 0.0001)
	require.GreaterOrEqual(t, titleSimilarity("Senior Backend Engineer", "Backend Engineer"), 0.6)
	require.Less(t, titleSimilarity("Marketing Manager", "Backend Engineer"), 0.6)
	require.Equal(t, 0.0, titleSimilarity("Update on your application", "Backend Engineer"))

	require.Equal(t, "acme", registrableLabel("jobs.acme.co.ke"))
	require.Equal(t, "acme", registrableLabel("acme.test"))
	require.Equal(t, "evil", registrableLabel("acme.evil.test"))

	require.True(t, VerifiedSender("jobs@acmeltd.com", "Acme Ltd"))
	require.True(t, VerifiedSender("jobs@acme.test", "Acme Ltd"))
	require.False(t, VerifiedSender("jobs@acme.evil.test", "Acme Ltd"), "subdomain spoof must not verify")
	require.False(t, VerifiedSender("jobs@acme-jobs.com", "Acme Ltd"), "lookalike label must not verify")
	require.False(t, VerifiedSender("recruiter@gmail.com", "Acme Ltd"), "free mailbox must not verify")
}
