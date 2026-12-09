package v1

import (
	"context"

	"github.com/stawi-opportunities/opportunities/pkg/cv"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// ScorerFixes is the production FixGenerator: cv.Scorer's deterministic
// priority fixes, worked out from the CV text and fields cv-extract
// carries. AI bullet rewrites are not attached (Rewrite stays empty).
type ScorerFixes struct{ Scorer *cv.Scorer }

// Generate returns no fixes for an envelope without the CV text: scoring
// an empty CV would tell every seeker to add a summary, skills and
// experience they may already have.
func (g ScorerFixes) Generate(ctx context.Context, in *eventsv1.CVExtractedV1) ([]PriorityFix, error) {
	if g.Scorer == nil || in == nil || in.ExtractedText == "" {
		return nil, nil
	}
	report := g.Scorer.Score(ctx, in.ExtractedText, cvFieldsFromExtracted(in), in.CurrentTitle)
	out := make([]PriorityFix, 0, len(report.PriorityFixes))
	for _, f := range report.PriorityFixes {
		out = append(out, PriorityFix{
			FixID:          f.ID,
			Title:          f.Title,
			ImpactLevel:    f.Impact,
			Category:       f.Category,
			Why:            f.Why,
			AutoApplicable: f.AutoApplicable,
			Suggestions:    f.Suggestions,
		})
	}
	return out, nil
}

func cvFieldsFromExtracted(in *eventsv1.CVExtractedV1) *extraction.CVFields {
	f := &extraction.CVFields{
		Name: in.Name, Email: in.Email, Phone: in.Phone, Location: in.Location,
		CurrentTitle: in.CurrentTitle, Bio: in.Bio, Seniority: in.Seniority,
		YearsExperience: in.YearsExperience, PrimaryIndustry: in.PrimaryIndustry,
		StrongSkills: in.StrongSkills, WorkingSkills: in.WorkingSkills,
		ToolsFrameworks: in.ToolsFrameworks, Certifications: in.Certifications,
		PreferredRoles: in.PreferredRoles, Languages: in.Languages,
		Education: in.Education, PreferredLocations: in.PreferredLocations,
		RemotePreference: in.RemotePreference,
	}
	for _, w := range in.WorkHistory {
		f.WorkHistory = append(f.WorkHistory, extraction.WorkHistoryEntry{
			Company: w.Company, Title: w.Title, StartDate: w.StartDate, EndDate: w.EndDate, Summary: w.Summary,
		})
	}
	return f
}
