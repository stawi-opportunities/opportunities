package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

// Draft is one persisted generated message draft.
type Draft struct {
	DraftID       string
	ApplicationID string
	Kind          string
	Subject       string
	Body          string
	Facts         []string
	Missing       []string
	// Provenance is deterministic or llm; Model is set for LLM drafts.
	Provenance string
	Model      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// DraftStore owns application_drafts.
type DraftStore struct{ db *sql.DB }

func NewDraftStore(db *sql.DB) *DraftStore { return &DraftStore{db: db} }

func scanDraft(row rowScanner) (*Draft, error) {
	var d Draft
	var factsRaw, missingRaw []byte
	if err := row.Scan(&d.DraftID, &d.ApplicationID, &d.Kind, &d.Subject, &d.Body,
		&factsRaw, &missingRaw, &d.Provenance, &d.Model, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(factsRaw, &d.Facts)
	_ = json.Unmarshal(missingRaw, &d.Missing)
	if d.Facts == nil {
		d.Facts = []string{}
	}
	if d.Missing == nil {
		d.Missing = []string{}
	}
	return &d, nil
}

const draftColumns = `draft_id, application_id, kind, subject, body, facts, missing, provenance, model, created_at, updated_at`

func (s *DraftStore) Create(ctx context.Context, d Draft) (*Draft, error) {
	facts, err := json.Marshal(nonNilStrings(d.Facts))
	if err != nil {
		return nil, fmt.Errorf("applications: encode draft facts: %w", err)
	}
	missing, err := json.Marshal(nonNilStrings(d.Missing))
	if err != nil {
		return nil, fmt.Errorf("applications: encode draft missing: %w", err)
	}
	if d.Kind == "" {
		d.Kind = "followup"
	}
	if d.Provenance == "" {
		d.Provenance = "deterministic"
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO application_drafts (draft_id, application_id, kind, subject, body, facts, missing, provenance, model)
VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb, $8, $9)`,
		d.DraftID, d.ApplicationID, d.Kind, d.Subject, d.Body, string(facts), string(missing), d.Provenance, d.Model)
	if err != nil {
		return nil, fmt.Errorf("applications: create draft: %w", err)
	}
	return s.Get(ctx, d.DraftID)
}

func (s *DraftStore) Get(ctx context.Context, draftID string) (*Draft, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+draftColumns+` FROM application_drafts WHERE draft_id = $1 AND deleted_at IS NULL`, draftID)
	d, err := scanDraft(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get draft: %w", err)
	}
	return d, nil
}

func (s *DraftStore) ListByApplication(ctx context.Context, applicationID string) ([]Draft, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+draftColumns+` FROM application_drafts
		  WHERE application_id = $1 AND deleted_at IS NULL
		  ORDER BY created_at DESC, draft_id DESC`, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list drafts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Draft, 0)
	for rows.Next() {
		d, scanErr := scanDraft(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan draft: %w", scanErr)
		}
		out = append(out, *d)
	}
	return out, rows.Err()
}

func (s *DraftStore) Update(ctx context.Context, draftID string, subject, body *string) (*Draft, error) {
	cur, err := s.Get(ctx, draftID)
	if err != nil {
		return nil, err
	}
	newSubject, newBody := cur.Subject, cur.Body
	if subject != nil {
		newSubject = *subject
	}
	if body != nil {
		newBody = *body
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE application_drafts SET subject = $2, body = $3, updated_at = now()
		  WHERE draft_id = $1 AND deleted_at IS NULL`, draftID, newSubject, newBody)
	if err != nil {
		return nil, fmt.Errorf("applications: update draft: %w", err)
	}
	return s.Get(ctx, draftID)
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// Interview is one candidate-recorded interview.
type Interview struct {
	InterviewID   string
	ApplicationID string
	StageType     string
	ScheduledAt   *time.Time
	Timezone      string
	Location      string
	MeetingLink   string
	Notes         string
	Status        string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// InterviewStore owns application_interviews.
type InterviewStore struct{ db *sql.DB }

func NewInterviewStore(db *sql.DB) *InterviewStore { return &InterviewStore{db: db} }

const interviewColumns = `interview_id, application_id, stage_type, scheduled_at, timezone,
 location, meeting_link, notes, status, created_at, updated_at`

func scanInterview(row rowScanner) (*Interview, error) {
	var iv Interview
	var scheduled sql.NullTime
	if err := row.Scan(&iv.InterviewID, &iv.ApplicationID, &iv.StageType, &scheduled, &iv.Timezone,
		&iv.Location, &iv.MeetingLink, &iv.Notes, &iv.Status, &iv.CreatedAt, &iv.UpdatedAt); err != nil {
		return nil, err
	}
	if scheduled.Valid {
		t := scheduled.Time
		iv.ScheduledAt = &t
	}
	return &iv, nil
}

func (s *InterviewStore) Create(ctx context.Context, iv Interview) (*Interview, error) {
	if iv.StageType == "" {
		iv.StageType = "other"
	}
	if iv.Status == "" {
		iv.Status = "scheduled"
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO application_interviews
  (interview_id, application_id, stage_type, scheduled_at, timezone, location, meeting_link, notes, status)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		iv.InterviewID, iv.ApplicationID, iv.StageType, iv.ScheduledAt, iv.Timezone,
		iv.Location, iv.MeetingLink, iv.Notes, iv.Status)
	if err != nil {
		return nil, fmt.Errorf("applications: create interview: %w", err)
	}
	return s.Get(ctx, iv.InterviewID)
}

func (s *InterviewStore) Get(ctx context.Context, interviewID string) (*Interview, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+interviewColumns+` FROM application_interviews
		  WHERE interview_id = $1 AND deleted_at IS NULL`, interviewID)
	iv, err := scanInterview(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get interview: %w", err)
	}
	return iv, nil
}

func (s *InterviewStore) ListByApplication(ctx context.Context, applicationID string) ([]Interview, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+interviewColumns+` FROM application_interviews
		  WHERE application_id = $1 AND deleted_at IS NULL
		  ORDER BY COALESCE(scheduled_at, created_at) DESC, interview_id DESC`, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list interviews: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Interview, 0)
	for rows.Next() {
		iv, scanErr := scanInterview(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan interview: %w", scanErr)
		}
		out = append(out, *iv)
	}
	return out, rows.Err()
}

func (s *InterviewStore) Update(ctx context.Context, iv Interview) (*Interview, error) {
	if iv.StageType == "" {
		iv.StageType = "other"
	}
	if iv.Status == "" {
		iv.Status = "scheduled"
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE application_interviews
   SET stage_type = $2, scheduled_at = $3, timezone = $4, location = $5,
       meeting_link = $6, notes = $7, status = $8, updated_at = now()
 WHERE interview_id = $1 AND deleted_at IS NULL`,
		iv.InterviewID, iv.StageType, iv.ScheduledAt, iv.Timezone, iv.Location,
		iv.MeetingLink, iv.Notes, iv.Status)
	if err != nil {
		return nil, fmt.Errorf("applications: update interview: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.Get(ctx, iv.InterviewID)
}

// InterviewPrep is one persisted interview brief.
type InterviewPrep struct {
	PrepID        string
	ApplicationID string
	InterviewID   string
	Content       json.RawMessage
	UserFeedback  string
	Status        string
	GeneratedAt   time.Time
	UpdatedAt     time.Time
}

// PrepStore owns interview_preps.
type PrepStore struct{ db *sql.DB }

func NewPrepStore(db *sql.DB) *PrepStore { return &PrepStore{db: db} }

const prepColumns = `prep_id, application_id, interview_id, content, user_feedback, status, generated_at, updated_at`

func scanPrep(row rowScanner) (*InterviewPrep, error) {
	var p InterviewPrep
	var content []byte
	if err := row.Scan(&p.PrepID, &p.ApplicationID, &p.InterviewID, &content,
		&p.UserFeedback, &p.Status, &p.GeneratedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.Content = json.RawMessage(content)
	return &p, nil
}

// Upsert stores one brief per application+interview. Regenerating replaces
// the content, resets feedback and reopens the brief.
func (s *PrepStore) Upsert(ctx context.Context, p InterviewPrep) (*InterviewPrep, error) {
	if len(p.Content) == 0 {
		p.Content = json.RawMessage(`{}`)
	}
	if p.Status == "" {
		p.Status = "active"
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO interview_preps
  (prep_id, application_id, interview_id, content, user_feedback, status, generated_at, updated_at)
VALUES ($1, $2, $3, $4::jsonb, '', $5, $6, now())
ON CONFLICT (application_id, interview_id) DO UPDATE SET
  content = EXCLUDED.content,
  user_feedback = '',
  status = 'active',
  generated_at = EXCLUDED.generated_at,
  updated_at = now()`,
		p.PrepID, p.ApplicationID, p.InterviewID, string(p.Content), p.Status, p.GeneratedAt)
	if err != nil {
		return nil, fmt.Errorf("applications: upsert prep: %w", err)
	}
	return s.GetByAppInterview(ctx, p.ApplicationID, p.InterviewID)
}

func (s *PrepStore) GetByAppInterview(ctx context.Context, applicationID, interviewID string) (*InterviewPrep, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+prepColumns+` FROM interview_preps
		  WHERE application_id = $1 AND interview_id = $2`, applicationID, interviewID)
	p, err := scanPrep(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get prep: %w", err)
	}
	return p, nil
}

func (s *PrepStore) Get(ctx context.Context, prepID string) (*InterviewPrep, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+prepColumns+` FROM interview_preps WHERE prep_id = $1`, prepID)
	p, err := scanPrep(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get prep: %w", err)
	}
	return p, nil
}

// LatestByApplication returns the most recently generated brief for an application.
func (s *PrepStore) LatestByApplication(ctx context.Context, applicationID string) (*InterviewPrep, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+prepColumns+` FROM interview_preps
		  WHERE application_id = $1
		  ORDER BY generated_at DESC, prep_id DESC LIMIT 1`, applicationID)
	p, err := scanPrep(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: latest prep: %w", err)
	}
	return p, nil
}

func (s *PrepStore) ListByApplication(ctx context.Context, applicationID string) ([]InterviewPrep, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+prepColumns+` FROM interview_preps
		  WHERE application_id = $1 ORDER BY generated_at DESC, prep_id DESC`, applicationID)
	if err != nil {
		return nil, fmt.Errorf("applications: list preps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]InterviewPrep, 0)
	for rows.Next() {
		p, scanErr := scanPrep(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("applications: scan prep: %w", scanErr)
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// UpdateFeedback stores the candidate's helpfulness vote and/or open/closed status.
func (s *PrepStore) UpdateFeedback(ctx context.Context, prepID string, feedback, status *string) (*InterviewPrep, error) {
	cur, err := s.Get(ctx, prepID)
	if err != nil {
		return nil, err
	}
	fb, st := cur.UserFeedback, cur.Status
	if feedback != nil {
		fb = *feedback
	}
	if status != nil {
		st = *status
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE interview_preps SET user_feedback = $2, status = $3, updated_at = now() WHERE prep_id = $1`,
		prepID, fb, st)
	if err != nil {
		return nil, fmt.Errorf("applications: update prep feedback: %w", err)
	}
	return s.Get(ctx, prepID)
}

// Offer is one candidate-recorded offer.
type Offer struct {
	OfferID             string
	ApplicationID       string
	BaseSalary          string
	Bonus               string
	Equity              string
	Benefits            string
	Location            string
	StartDate           string
	Currency            string
	Notes               string
	Guidance            json.RawMessage
	GuidanceGeneratedAt *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// OfferStore owns application_offers.
type OfferStore struct{ db *sql.DB }

func NewOfferStore(db *sql.DB) *OfferStore { return &OfferStore{db: db} }

const offerColumns = `offer_id, application_id, base_salary, bonus, equity, benefits,
 location, start_date, currency, notes, guidance, guidance_generated_at, created_at, updated_at`

func scanOffer(row rowScanner) (*Offer, error) {
	var o Offer
	var guidance []byte
	var generated sql.NullTime
	if err := row.Scan(&o.OfferID, &o.ApplicationID, &o.BaseSalary, &o.Bonus, &o.Equity,
		&o.Benefits, &o.Location, &o.StartDate, &o.Currency, &o.Notes, &guidance,
		&generated, &o.CreatedAt, &o.UpdatedAt); err != nil {
		return nil, err
	}
	o.Guidance = json.RawMessage(guidance)
	if generated.Valid {
		t := generated.Time
		o.GuidanceGeneratedAt = &t
	}
	return &o, nil
}

func (s *OfferStore) GetByApplication(ctx context.Context, applicationID string) (*Offer, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+offerColumns+` FROM application_offers WHERE application_id = $1`, applicationID)
	o, err := scanOffer(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("applications: get offer: %w", err)
	}
	return o, nil
}

// UpsertComponents creates or updates the recorded offer components. Any
// previously generated guidance is cleared because it no longer matches.
func (s *OfferStore) UpsertComponents(ctx context.Context, o Offer) (*Offer, error) {
	if o.OfferID == "" {
		o.OfferID = NewID()
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO application_offers
  (offer_id, application_id, base_salary, bonus, equity, benefits, location, start_date, currency, notes)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (application_id) DO UPDATE SET
  base_salary = EXCLUDED.base_salary,
  bonus = EXCLUDED.bonus,
  equity = EXCLUDED.equity,
  benefits = EXCLUDED.benefits,
  location = EXCLUDED.location,
  start_date = EXCLUDED.start_date,
  currency = EXCLUDED.currency,
  notes = EXCLUDED.notes,
  guidance = '{}'::jsonb,
  guidance_generated_at = NULL,
  updated_at = now()`,
		o.OfferID, o.ApplicationID, o.BaseSalary, o.Bonus, o.Equity, o.Benefits,
		o.Location, o.StartDate, o.Currency, o.Notes)
	if err != nil {
		return nil, fmt.Errorf("applications: upsert offer: %w", err)
	}
	return s.GetByApplication(ctx, o.ApplicationID)
}

// SaveGuidance stores generated negotiation guidance on an existing offer row.
func (s *OfferStore) SaveGuidance(ctx context.Context, applicationID string, guidance json.RawMessage, at time.Time) (*Offer, error) {
	if len(guidance) == 0 {
		guidance = json.RawMessage(`{}`)
	}
	res, err := s.db.ExecContext(ctx, `
UPDATE application_offers SET guidance = $2::jsonb, guidance_generated_at = $3, updated_at = now()
 WHERE application_id = $1`, applicationID, string(guidance), at)
	if err != nil {
		return nil, fmt.Errorf("applications: save offer guidance: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetByApplication(ctx, applicationID)
}

// JobContext loads the stored public job posting for an opportunity id.
// Stawi Hire opportunity ids (stawi_hire:...) are not in the catalogue and
// return nil, so callers fall back to the application's own job snapshot.
func (s *Store) JobContext(ctx context.Context, opportunityID string) (*JobContext, error) {
	opportunityID = strings.TrimSpace(opportunityID)
	if opportunityID == "" {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
SELECT canonical_id, COALESCE(title,''), COALESCE(issuing_entity,''), COALESCE(apply_url,''),
       COALESCE(description,''), COALESCE(city,''), COALESCE(region,''), COALESCE(country,''),
       COALESCE(remote,false), COALESCE(employment_type,''), COALESCE(seniority,''),
       COALESCE(currency,''), amount_min, amount_max, posted_at, deadline
FROM opportunities WHERE canonical_id = $1`, opportunityID)
	var j JobContext
	var amountMin, amountMax sql.NullFloat64
	var postedAt, deadline sql.NullTime
	err := row.Scan(&j.OpportunityID, &j.Title, &j.Employer, &j.URL, &j.Description,
		&j.City, &j.Region, &j.Country, &j.Remote, &j.EmploymentType, &j.Seniority,
		&j.Currency, &amountMin, &amountMax, &postedAt, &deadline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("applications: load job context: %w", err)
	}
	if amountMin.Valid {
		v := amountMin.Float64
		j.AmountMin = &v
	}
	if amountMax.Valid {
		v := amountMax.Float64
		j.AmountMax = &v
	}
	if postedAt.Valid {
		t := postedAt.Time
		j.PostedAt = &t
	}
	if deadline.Valid {
		t := deadline.Time
		j.Deadline = &t
	}
	return &j, nil
}

// CandidateContext loads the candidate's real profile/CV fields for grounded
// prep briefs. Missing rows/fields stay empty; nothing is synthesised.
func (s *Store) CandidateContext(ctx context.Context, candidateID string) (*CandidateContext, error) {
	candidateID = strings.TrimSpace(candidateID)
	if candidateID == "" {
		return nil, nil
	}
	var (
		c            CandidateContext
		profileRow   string
		skills       pq.StringArray
		strong       pq.StringArray
		working      pq.StringArray
		workRaw      string
		languagesRaw string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(name,''), COALESCE(current_title,''), COALESCE(target_job_title,''),
       COALESCE(seniority,''), COALESCE(experience_level,''), COALESCE(years_experience,0),
       COALESCE(skills,'{}'), COALESCE(strong_skills,'{}'), COALESCE(working_skills,'{}'),
       COALESCE(certifications,''), COALESCE(education,''), COALESCE(languages,''),
       COALESCE(bio,''), COALESCE(work_history,'[]')::text, COALESCE(id,''), COALESCE(profile_id,'')
FROM candidate_profiles
WHERE (profile_id = $1 OR id = $1) AND deleted_at IS NULL
ORDER BY CASE WHEN profile_id = $1 THEN 0 ELSE 1 END
LIMIT 1`, candidateID).Scan(&c.Name, &c.CurrentTitle, &c.TargetJobTitle, &c.Seniority, new(string),
		&c.YearsExperience, &skills, &strong, &working, &c.Certifications, &c.Education,
		&languagesRaw, &c.Bio, &workRaw, new(string), &profileRow)
	if errors.Is(err, sql.ErrNoRows) {
		return s.candidatePlacementOnly(ctx, candidateID)
	}
	if err != nil {
		return nil, fmt.Errorf("applications: load candidate context: %w", err)
	}
	c.Skills = []string(skills)
	c.StrongSkills = []string(strong)
	c.WorkingSkills = []string(working)
	c.WorkHistory = parseWorkHistory(workRaw)
	for _, lang := range strings.FieldsFunc(languagesRaw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' }) {
		if v := strings.TrimSpace(lang); v != "" {
			c.Languages = append(c.Languages, v)
		}
	}
	if profileRow == "" {
		profileRow = candidateID
	}
	// Placement summary text (CV extraction) fills any gaps.
	summary, qual, err := s.candidatePlacementText(ctx, candidateID, profileRow)
	if err != nil {
		return nil, err
	}
	c.SummaryText, c.Qualifications = summary, qual
	return &c, nil
}

func (s *Store) candidatePlacementOnly(ctx context.Context, candidateID string) (*CandidateContext, error) {
	summary, qual, err := s.candidatePlacementText(ctx, candidateID, candidateID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(summary) == "" && strings.TrimSpace(qual) == "" {
		return nil, nil
	}
	return &CandidateContext{SummaryText: summary, Qualifications: qual}, nil
}

func (s *Store) candidatePlacementText(ctx context.Context, ids ...string) (string, string, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT summary_text, qualifications_text FROM candidate_placement_profiles
WHERE candidate_id = ANY($1)
ORDER BY updated_at DESC LIMIT 1`, pq.Array(ids))
	if err != nil {
		return "", "", fmt.Errorf("applications: load placement profile: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var summary, qual string
		if err := rows.Scan(&summary, &qual); err != nil {
			return "", "", fmt.Errorf("applications: scan placement profile: %w", err)
		}
		return summary, qual, nil
	}
	return "", "", rows.Err()
}

func parseWorkHistory(raw string) []CandidateWorkEntry {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil
	}
	out := make([]CandidateWorkEntry, 0, len(rows))
	for _, r := range rows {
		str := func(keys ...string) string {
			for _, k := range keys {
				if v, ok := r[k]; ok {
					if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
						return strings.TrimSpace(s)
					}
				}
			}
			return ""
		}
		e := CandidateWorkEntry{
			Title:   str("title", "role", "position"),
			Company: str("company", "employer", "organisation", "organization"),
			Summary: str("summary", "description", "responsibilities"),
		}
		start, end := str("start_date", "start", "from"), str("end_date", "end", "to")
		if start != "" || end != "" {
			e.Dates = joinNonEmpty(" – ", start, end)
		} else {
			e.Dates = str("dates", "period")
		}
		if e.Title != "" || e.Company != "" || e.Summary != "" {
			out = append(out, e)
		}
	}
	return out
}
