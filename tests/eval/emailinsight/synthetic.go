package emailinsight_eval

import (
	"fmt"
	"time"

	emailinsight "github.com/stawi-opportunities/opportunities/pkg/emailinsight"
)

type kindSpec struct {
	kind  string
	count int
}

// SyntheticSamples returns a deterministic, code-generated corpus of 320
// synthetic labelled emails for exercising the evaluation harness. It is NOT a
// human-labelled production sample: every sample is marked synthetic_fixture /
// HumanLabelled=false, and its results must never be reported as the real
// >=300-email measurement required by P1-01.
func SyntheticSamples() []emailinsight.LabelledSample {
	specs := []kindSpec{
		{emailinsight.KindUnrelated, 45},
		{emailinsight.KindInterviewInvite, 40},
		{emailinsight.KindInterviewChange, 20},
		{emailinsight.KindInterviewCancel, 20},
		{emailinsight.KindOffer, 30},
		{emailinsight.KindRejection, 40},
		{emailinsight.KindAssessment, 30},
		{emailinsight.KindScreening, 30},
		{emailinsight.KindInfoRequest, 20},
		{emailinsight.KindAcknowledgement, 20},
		{emailinsight.KindRecruiterReply, 25},
	}
	base := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	out := make([]emailinsight.LabelledSample, 0, 320)
	seq := 0
	for _, spec := range specs {
		for j := 0; j < spec.count; j++ {
			seq++
			received := base.Add(time.Duration(seq) * time.Hour)
			applied := received.Add(-48 * time.Hour)
			email, apps, threadLinks, trueApp := syntheticLinkCase(seq, received, applied)

			predictedKind := spec.kind
			predictedConfidence := 0.72 + float64((j*7)%20)*0.012
			switch {
			case spec.kind == emailinsight.KindUnrelated && j < 3:
				// Accepted false-positive interview detections in the fixture,
				// so fixture precision is measured rather than assumed at 1.0.
				predictedKind = emailinsight.KindInterviewInvite
				predictedConfidence = 0.78
			case spec.kind == emailinsight.KindUnrelated && j < 12:
				predictedKind = emailinsight.KindInterviewInvite
				predictedConfidence = 0.56
			case spec.kind == emailinsight.KindUnrelated && j < 18:
				predictedKind = emailinsight.KindScreening
				predictedConfidence = 0.52
			case spec.kind != emailinsight.KindUnrelated && j%10 == 7:
				// Genuine signal below its kind threshold (recall loss).
				predictedConfidence = defaultThresholdFor(spec.kind) - 0.04
			case spec.kind != emailinsight.KindUnrelated && j%13 == 11:
				// Misclassified into another kind at low confidence (filtered).
				predictedKind = otherKind(spec.kind)
				predictedConfidence = 0.50
			}
			sample := emailinsight.LabelledSample{
				ID:                       fmt.Sprintf("syn-%03d", seq),
				LabelSource:              "synthetic_fixture",
				HumanLabelled:            false,
				PredictedKind:            predictedKind,
				PredictedConfidence:      emailinsightRounded(predictedConfidence),
				TrueKind:                 spec.kind,
				TrueRelevant:             spec.kind != emailinsight.KindUnrelated,
				TrueApplicationID:        trueApp,
				Email:                    email,
				Applications:             apps,
				ThreadLinkedApplications: threadLinks,
			}
			// The LLM suggestion is deliberately wrong on every fourth linked
			// fixture to exercise validation/override.
			if trueApp != "" && seq%4 == 0 {
				sample.PredictedApplicationID = "app-wrong"
			} else if trueApp != "" {
				sample.PredictedApplicationID = trueApp
			}
			out = append(out, sample)
		}
	}
	return out
}

func emailinsightRounded(v float64) float64 {
	// Keep fixture confidence numbers to four decimals.
	return float64(int(v*10000+0.5)) / 10000
}

func defaultThresholdFor(kind string) float64 {
	return emailinsight.ThresholdForKind(kind, nil, 0)
}

func otherKind(kind string) string {
	switch kind {
	case emailinsight.KindInterviewInvite:
		return emailinsight.KindOffer
	case emailinsight.KindInterviewChange:
		return emailinsight.KindInterviewInvite
	case emailinsight.KindInterviewCancel:
		return emailinsight.KindRejection
	default:
		return emailinsight.KindRecruiterReply
	}
}

func syntheticLinkCase(seq int, received, applied time.Time) (
	emailinsight.LabelledEmail,
	[]emailinsight.LabelledApplication,
	[]string,
	string,
) {
	backend := emailinsight.LabelledApplication{
		ApplicationID: "app-1", OpportunityID: "opp-1", Title: "Backend Engineer",
		Employer: "Acme Ltd", JobURL: "https://acme.test/jobs/backend", AppliedAt: applied,
	}
	analyst := emailinsight.LabelledApplication{
		ApplicationID: "app-2", OpportunityID: "opp-2", Title: "Data Analyst",
		Employer: "Beta Corp", JobURL: "https://beta.test/jobs/analyst", AppliedAt: applied,
	}
	switch seq % 7 {
	case 0:
		return emailinsight.LabelledEmail{
			FromDomain: "acme.test", Subject: "Update on your application", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backend}, nil, "app-1"
	case 1:
		return emailinsight.LabelledEmail{
			FromDomain: "relay.test", Subject: "Interview invitation - Backend Engineer",
			Role: "Backend Engineer", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backend, analyst}, nil, "app-1"
	case 2:
		return emailinsight.LabelledEmail{
			FromDomain: "relay.test", ThreadID: fmt.Sprintf("thread-%03d", seq),
			Subject: "Update on your application", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backend, analyst}, []string{"app-2"}, "app-2"
	case 3:
		return emailinsight.LabelledEmail{
			FromDomain: "acme-jobs.evil.test", Subject: "Update on your application",
			Employer: "Acme Ltd", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backend}, nil, ""
	case 4:
		futureApplied := received.Add(24 * time.Hour)
		backendLater := backend
		backendLater.AppliedAt = futureApplied
		return emailinsight.LabelledEmail{
			FromDomain: "acme.test", Subject: "Interview invitation - Backend Engineer",
			Role: "Backend Engineer", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backendLater}, nil, ""
	case 5:
		dup := backend
		dup.ApplicationID = "app-2"
		dup.OpportunityID = "opp-2"
		return emailinsight.LabelledEmail{
			FromDomain: "acme.test", Subject: "Update on your application", ReceivedAt: received,
		}, []emailinsight.LabelledApplication{backend, dup}, nil, ""
	default:
		return emailinsight.LabelledEmail{
			FromDomain: "news.test", Subject: "Weekly newsletter", ReceivedAt: received,
		}, nil, nil, ""
	}
}
