// Package cvreport is the business layer of CV advice: it reads a seeker's
// CV and the job they want, and scores one for the other. The paid report
// email and the advice on the site both come from here, so they agree.
package cvreport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// minText is the shortest CV text worth scoring.
const minText = 40

// storedTextCap is where placement cuts the CV text it stores; a text this
// long may have lost its end.
const storedTextCap = 6000

// CV is a seeker's CV as the report reads it.
type CV struct {
	Text       string
	Fields     *extraction.CVFields
	TargetRole string
}

// Scorable reports whether there is enough CV to score.
func (c CV) Scorable() bool { return len(strings.TrimSpace(c.Text)) >= minText }

// Service reads and scores CVs.
type Service struct {
	DB     *sql.DB
	Scorer *cv.Scorer
}

// Read loads the seeker's CV. The text is the CV they gave us, never the
// matching summary built from it: that one also holds their preferences,
// the chat and our own notes, which are not theirs to be scored on. Without
// a CV text it is what they filled in on the CV page. A seeker with neither
// gives a CV that is not Scorable.
func (s *Service) Read(ctx context.Context, candidateID string) (CV, error) {
	if s == nil || s.DB == nil {
		return CV{}, errors.New("cvreport: service is not configured")
	}
	pf, _, err := candidatestore.GetProfileFields(ctx, s.DB, candidateID)
	if err != nil && !errors.Is(err, candidatestore.ErrProfileNotFound) {
		return CV{}, fmt.Errorf("cvreport: profile: %w", err)
	}
	out := CV{Fields: cvupload.FieldsFromProfile(pf)}
	if pf != nil {
		out.TargetRole = firstNonEmpty(append([]string{pf.TargetJobTitle, pf.CurrentTitle}, pf.PreferredRoles...)...)
		if len(out.Fields.StrongSkills) == 0 {
			out.Fields.StrongSkills = pf.Skills
		}
	}

	var stored string
	err = s.DB.QueryRowContext(ctx,
		`SELECT qualifications_text FROM candidate_placement_profiles WHERE candidate_id = $1`, candidateID).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return CV{}, fmt.Errorf("cvreport: cv text: %w", err)
	}
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(stored), "## Qualifications"))
	page := pageText(out.Fields)
	switch {
	case !placement.LooksLikeCV(text):
		out.Text = page
	case len([]rune(text)) >= storedTextCap:
		out.Text = text + "\n\n" + page
	default:
		out.Text = text
	}
	return out, nil
}

// Report scores the seeker's CV for the job they want, nil when there is
// not enough CV to score.
func (s *Service) Report(ctx context.Context, candidateID string) (*cv.CVStrengthReport, CV, error) {
	c, err := s.Read(ctx, candidateID)
	if err != nil || !c.Scorable() {
		return nil, c, err
	}
	return s.Scorer.Score(ctx, c.Text, c.Fields, c.TargetRole), c, nil
}

// pageText writes the CV page out as a CV: its sections, under the headings
// the page shows, leaving out the empty ones.
func pageText(f *extraction.CVFields) string {
	var b strings.Builder
	section := func(heading string, lines ...string) {
		body := strings.TrimSpace(strings.Join(nonEmpty(lines), "\n"))
		if body == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		if heading != "" {
			b.WriteString(heading + "\n")
		}
		b.WriteString(body)
	}
	section("", f.Name, f.CurrentTitle)
	section("Profile", f.Bio)
	section("Skills", strings.Join(append(append(append([]string{}, f.StrongSkills...), f.WorkingSkills...), f.ToolsFrameworks...), ", "))
	var jobs []string
	for _, w := range f.WorkHistory {
		jobs = append(jobs, strings.Join(nonEmpty([]string{w.Title, w.Company, w.StartDate, w.EndDate}), ", "), w.Summary)
	}
	section("Work experience", jobs...)
	var schools []string
	for _, e := range f.EducationHistory {
		schools = append(schools, strings.Join(nonEmpty([]string{e.Degree, e.Field, e.School, e.EndDate}), ", "))
	}
	if len(schools) == 0 {
		schools = []string{f.Education}
	}
	section("Education", schools...)
	section("Certificates", f.Certifications...)
	section("Languages", strings.Join(f.Languages, ", "))
	return b.String()
}

func nonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func firstNonEmpty(in ...string) string {
	if v := nonEmpty(in); len(v) > 0 {
		return v[0]
	}
	return ""
}

// Fixes is the advice of the report as the site shows it. ok is false when
// there is not enough CV to advise on.
func (s *Service) Fixes(ctx context.Context, candidateID string) (fixes []candidatestore.CVFix, ok bool, err error) {
	r, _, err := s.Report(ctx, candidateID)
	if err != nil || r == nil {
		return nil, false, err
	}
	fixes = make([]candidatestore.CVFix, 0, len(r.PriorityFixes))
	for _, f := range r.PriorityFixes {
		fixes = append(fixes, candidatestore.CVFix{
			ID: f.ID, Title: f.Title, Impact: f.Impact, Category: f.Category, Why: f.Why, Suggestions: f.Suggestions,
		})
	}
	return fixes, true, nil
}
