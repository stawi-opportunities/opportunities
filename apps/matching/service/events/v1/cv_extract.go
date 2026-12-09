// Package v1 holds the candidate-CV pipeline subscribers for
// apps/matching — cv-extract, cv-improve, cv-embed. Each implements
// Frame's queue.SubscribeWorker contract so the chain is durable and
// retry-safe in the face of transient LLM/embedding failures.
//
// External LLM/embedding calls (Cloudflare AI Gateway, TEI) take
// seconds and may fail; per the Frame async decision tree the right
// abstraction is Frame Queue, not Frame Events. The chain semantics
// (cv_uploaded → cv_extracted → cv_improved → cv_embedded) are
// unchanged; only the underlying delivery mechanism differs.
package v1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// CVExtractor abstracts extraction.Extractor.ExtractCV so tests can
// inject a deterministic fake.
type CVExtractor interface {
	ExtractCV(ctx context.Context, text string) (*extraction.CVFields, error)
}

// ScoreComponents mirrors cv.ScoreComponents but is redeclared here so
// the handler file's dependency graph stays shallow (cv.Scorer is the
// production implementer).
type ScoreComponents struct {
	ATS      int
	Keywords int
	Impact   int
	RoleFit  int
	Clarity  int
	Overall  int
}

// CVScorer abstracts cv.Scorer.Score.
type CVScorer interface {
	Score(ctx context.Context, cvText string, fields *extraction.CVFields, targetRole string) *ScoreComponents
}

// CVExtractDeps bundles collaborators.
type CVExtractDeps struct {
	Svc                   *frame.Service
	Extractor             CVExtractor
	Scorer                CVScorer
	ExtractorModelVersion string
	ScorerModelVersion    string
	// PublishRef is the queue publisher reference used to forward
	// CVExtractedV1 envelopes to the cv-improve / cv-embed stages.
	// Defaults to SubjectCVImprove when empty (the cv-extract handler
	// emits to BOTH improve and embed; see Handle).
	PublishImproveRef string
	PublishEmbedRef   string
	// Structurer sections uploads that carry a StructureJobID and merges
	// the result into the profile (cvupload.Service). Envelopes without
	// a job id, or a nil Structurer, use Extractor alone.
	Structurer CVStructureRunner
}

// CVStructureRunner is cvupload.Service.
type CVStructureRunner interface {
	StructureCV(ctx context.Context, in cvupload.StructureInput) (*cvupload.StructureResult, error)
	MarkPublished(ctx context.Context, jobID string) error
}

// CVExtractHandler consumes the cv-extract queue subject and publishes
// CVExtractedV1 envelopes to the improve + embed subjects.
type CVExtractHandler struct {
	deps CVExtractDeps
}

// NewCVExtractHandler wires the handler.
func NewCVExtractHandler(deps CVExtractDeps) *CVExtractHandler {
	if deps.PublishImproveRef == "" {
		deps.PublishImproveRef = eventsv1.SubjectCVImprove
	}
	if deps.PublishEmbedRef == "" {
		deps.PublishEmbedRef = eventsv1.SubjectCVEmbed
	}
	return &CVExtractHandler{deps: deps}
}

// Handle implements queue.SubscribeWorker. The candidate_id +
// cv_version pair is the dedup key — re-delivery from NATS won't
// double-write because candidate persistence keys on (candidate_id,
// cv_version); extraction is content-deterministic modulo provider variance.
func (h *CVExtractHandler) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	if len(payload) == 0 {
		return errors.New("cv-extract: empty payload")
	}
	var env eventsv1.Envelope[eventsv1.CVUploadedV1]
	if err := json.Unmarshal(payload, &env); err != nil {
		return fmt.Errorf("cv-extract: decode: %w", err)
	}
	in := env.Payload

	log := util.Log(ctx).WithField("candidate_id", in.CandidateID).WithField("cv_version", in.CVVersion)

	if in.ExtractedText == "" {
		log.Warn("cv-extract: empty text; skipping")
		return nil
	}

	var fields *extraction.CVFields
	var err error
	// published: an earlier delivery sectioned this job and published the
	// downstream stages; only the idempotent embed is re-sent.
	published := false
	if in.StructureJobID != "" && h.deps.Structurer != nil {
		var res *cvupload.StructureResult
		res, err = h.deps.Structurer.StructureCV(ctx, cvupload.StructureInput{
			JobID:       in.StructureJobID,
			CandidateID: in.CandidateID,
			Text:        in.ExtractedText,
		})
		if errors.Is(err, cvupload.ErrStructureRejected) {
			// The job is failed and the candidate told; redelivery would
			// only repeat the GPU work. cv-improve and cv-embed are skipped
			// on purpose: both consume the sectioned fields, which do not
			// exist. Matching is unaffected, because the upload already
			// rebuilt and embedded the placement profile from the CV text.
			// A fresh upload re-runs the whole chain.
			log.WithError(err).Warn("cv-extract: CV not sectioned; job failed")
			return nil
		}
		if err == nil {
			fields, published = res.Fields, res.AlreadyDone && res.Published
		}
	} else {
		fields, err = h.deps.Extractor.ExtractCV(ctx, in.ExtractedText)
	}
	if err != nil {
		return fmt.Errorf("cv-extract: ExtractCV: %w", err)
	}
	var sc *ScoreComponents
	if published {
		// A redelivery after the job finished and its downstream stages
		// went out: improve already has the first delivery's scores.
		// Re-send only the idempotent embed, from the full stored
		// profile, with no LLM call. (Done but unpublished, say a failed
		// improve publish, runs the full fan-out again.)
		sc = &ScoreComponents{}
	} else {
		// Scoring is enrichment nobody waits on.
		sc = h.deps.Scorer.Score(extraction.WithChatPriority(ctx, extraction.PriorityBackground), in.ExtractedText, fields, "")
	}

	out := eventsv1.CVExtractedV1{
		CandidateID:         in.CandidateID,
		CVVersion:           in.CVVersion,
		Name:                fields.Name,
		Email:               fields.Email,
		Phone:               fields.Phone,
		Location:            fields.Location,
		CurrentTitle:        fields.CurrentTitle,
		Bio:                 fields.Bio,
		Seniority:           fields.Seniority,
		YearsExperience:     fields.YearsExperience,
		PrimaryIndustry:     fields.PrimaryIndustry,
		StrongSkills:        fields.StrongSkills,
		WorkingSkills:       fields.WorkingSkills,
		ToolsFrameworks:     fields.ToolsFrameworks,
		Certifications:      fields.Certifications,
		PreferredRoles:      fields.PreferredRoles,
		Languages:           fields.Languages,
		Education:           fields.Education,
		PreferredLocations:  fields.PreferredLocations,
		RemotePreference:    fields.RemotePreference,
		SalaryMin:           parseSalaryClamped(fields.SalaryMin),
		SalaryMax:           parseSalaryClamped(fields.SalaryMax),
		Currency:            fields.Currency,
		ScoreATS:            sc.ATS,
		ScoreKeywords:       sc.Keywords,
		ScoreImpact:         sc.Impact,
		ScoreRoleFit:        sc.RoleFit,
		ScoreClarity:        sc.Clarity,
		ScoreOverall:        sc.Overall,
		ModelVersionExtract: h.deps.ExtractorModelVersion,
		ModelVersionScore:   h.deps.ScorerModelVersion,
		ExtractedText:       in.ExtractedText,
		WorkHistory:         workEntries(fields.WorkHistory),
	}

	envOut := eventsv1.NewEnvelope(eventsv1.TopicCVExtracted, out)
	body, err := json.Marshal(envOut)
	if err != nil {
		return fmt.Errorf("cv-extract: marshal: %w", err)
	}
	// Fan out to both improve + embed. Each is its own durable
	// consumer; failures in one don't block the other.
	qm := h.deps.Svc.QueueManager()
	if !published {
		if err := qm.Publish(ctx, h.deps.PublishImproveRef, body); err != nil {
			return fmt.Errorf("cv-extract: publish improve: %w", err)
		}
	}
	if err := qm.Publish(ctx, h.deps.PublishEmbedRef, body); err != nil {
		return fmt.Errorf("cv-extract: publish embed: %w", err)
	}
	if in.StructureJobID != "" && h.deps.Structurer != nil && !published {
		if err := h.deps.Structurer.MarkPublished(ctx, in.StructureJobID); err != nil {
			// Redelivery re-sends improve and embed; both are idempotent.
			return fmt.Errorf("cv-extract: mark published: %w", err)
		}
	}
	log.WithField("score_overall", out.ScoreOverall).Info("cv-extract: done")
	return nil
}

// parseSalaryClamped normalises extraction.CVFields' string salary
// fields (LLM output: "80000", "85k", "120,000") into the int form
// used by CVExtractedV1. Non-parseable values clamp to 0. Handles
// "k"/"K" suffix by multiplying by 1000. Strips commas and whitespace.
func parseSalaryClamped(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	mult := 1
	if strings.HasSuffix(lower, "k") {
		mult = 1000
		lower = lower[:len(lower)-1]
	}
	// Strip commas and spaces.
	lower = strings.ReplaceAll(lower, ",", "")
	lower = strings.TrimSpace(lower)
	n, err := strconv.ParseFloat(lower, 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	// Clamp before converting: int(1e30) is undefined and wraps to a
	// negative or garbage salary.
	if v := n * float64(mult); v < maxSalary {
		return int(v)
	}
	return maxSalary
}

// maxSalary caps a parsed CV salary. It is far above any real annual figure
// in any currency the product handles, and keeps the int (and the real
// column it ends up in) well-defined.
const maxSalary = 2_000_000_000

func workEntries(in []extraction.WorkHistoryEntry) []eventsv1.CVWorkEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]eventsv1.CVWorkEntry, 0, len(in))
	for _, w := range in {
		out = append(out, eventsv1.CVWorkEntry{
			Company: w.Company, Title: w.Title, StartDate: w.StartDate, EndDate: w.EndDate, Summary: w.Summary,
		})
	}
	return out
}
