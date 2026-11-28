package extraction

import (
	"bytes"
	"encoding/json"
	"math"
	"regexp"
	"strings"
)

// Model output is decoded tolerantly: the model is asked for a schema but
// drifts (numbers for salary strings, "7+ years" for an integer, null, a
// scalar instead of a list, one object instead of a list of objects). A
// field of the wrong shape is coerced when the intent is clear and dropped
// otherwise; it never fails the whole CV. Semantic checks happen afterwards
// in normalizeCVFields.

// cvFieldsWire mirrors CVFields with tolerant field types.
type cvFieldsWire struct {
	Name               looseString  `json:"name"`
	Email              looseStrings `json:"email"`
	Emails             looseStrings `json:"emails"`
	Phone              looseStrings `json:"phone"`
	Phones             looseStrings `json:"phones"`
	Location           looseString  `json:"location"`
	CurrentTitle       looseString  `json:"current_title"`
	Bio                looseString  `json:"bio"`
	Seniority          looseString  `json:"seniority"`
	YearsExperience    looseInt     `json:"years_experience"`
	PrimaryIndustry    looseString  `json:"primary_industry"`
	StrongSkills       looseStrings `json:"strong_skills"`
	WorkingSkills      looseStrings `json:"working_skills"`
	ToolsFrameworks    looseStrings `json:"tools_frameworks"`
	Certifications     looseStrings `json:"certifications"`
	PreferredRoles     looseStrings `json:"preferred_roles"`
	Languages          looseStrings `json:"languages"`
	Education          looseString  `json:"education"`
	EducationHistory   looseObjects `json:"education_history"`
	WorkHistory        looseObjects `json:"work_history"`
	PreferredLocations looseStrings `json:"preferred_locations"`
	RemotePreference   looseString  `json:"remote_preference"`
	SalaryMin          looseString  `json:"salary_min"`
	SalaryMax          looseString  `json:"salary_max"`
	Currency           looseString  `json:"currency"`
}

type workHistoryWire struct {
	Company   looseString `json:"company"`
	Title     looseString `json:"title"`
	StartDate looseString `json:"start_date"`
	EndDate   looseString `json:"end_date"`
	Summary   looseString `json:"summary"`
}

type educationWire struct {
	School    looseString `json:"school"`
	Degree    looseString `json:"degree"`
	Field     looseString `json:"field"`
	StartDate looseString `json:"start_date"`
	EndDate   looseString `json:"end_date"`
	Notes     looseString `json:"notes"`
}

func (w *cvFieldsWire) toFields() *CVFields {
	f := &CVFields{
		Name:               string(w.Name),
		Email:              first(w.Email),
		Emails:             append(rest(w.Email), w.Emails...),
		Phone:              first(w.Phone),
		Phones:             append(rest(w.Phone), w.Phones...),
		Location:           string(w.Location),
		CurrentTitle:       string(w.CurrentTitle),
		Bio:                string(w.Bio),
		Seniority:          string(w.Seniority),
		YearsExperience:    int(w.YearsExperience),
		PrimaryIndustry:    string(w.PrimaryIndustry),
		StrongSkills:       []string(w.StrongSkills),
		WorkingSkills:      []string(w.WorkingSkills),
		ToolsFrameworks:    []string(w.ToolsFrameworks),
		Certifications:     []string(w.Certifications),
		PreferredRoles:     []string(w.PreferredRoles),
		Languages:          []string(w.Languages),
		Education:          string(w.Education),
		PreferredLocations: []string(w.PreferredLocations),
		RemotePreference:   string(w.RemotePreference),
		SalaryMin:          string(w.SalaryMin),
		SalaryMax:          string(w.SalaryMax),
		Currency:           string(w.Currency),
	}
	for _, raw := range w.WorkHistory {
		var e workHistoryWire
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		f.WorkHistory = append(f.WorkHistory, WorkHistoryEntry{
			Company: string(e.Company), Title: string(e.Title),
			StartDate: string(e.StartDate), EndDate: string(e.EndDate),
			Summary: string(e.Summary),
		})
	}
	for _, raw := range w.EducationHistory {
		var e educationWire
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		f.EducationHistory = append(f.EducationHistory, EducationEntry{
			School: string(e.School), Degree: string(e.Degree), Field: string(e.Field),
			StartDate: string(e.StartDate), EndDate: string(e.EndDate), Notes: string(e.Notes),
		})
	}
	return f
}

// first and rest split a single-value field the model returned as a list:
// the first entry is the primary value, the rest join the plural list.
func first(xs []string) string {
	if len(xs) == 0 {
		return ""
	}
	return xs[0]
}

func rest(xs []string) []string {
	if len(xs) < 2 {
		return nil
	}
	return append([]string(nil), xs[1:]...)
}

// looseString accepts a string, number, bool or null; a list of scalars
// is joined. Objects decode to "".
type looseString string

func (s *looseString) UnmarshalJSON(b []byte) error {
	*s = looseString(scalarText(b))
	if *s != "" {
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	parts := make([]string, 0, len(list))
	for _, item := range list {
		if t := strings.TrimSpace(scalarText(item)); t != "" {
			parts = append(parts, t)
		}
	}
	sep := ", "
	for _, p := range parts {
		if strings.HasSuffix(p, ".") {
			sep = " " // sentences: "A. B."
			break
		}
	}
	*s = looseString(strings.Join(parts, sep))
	return nil
}

// looseStrings accepts a list (scalar elements kept, others dropped), a
// single scalar (one-element list) or null.
type looseStrings []string

func (s *looseStrings) UnmarshalJSON(b []byte) error {
	*s = nil
	var list []json.RawMessage
	if json.Unmarshal(b, &list) != nil {
		if t := strings.TrimSpace(scalarText(b)); t != "" {
			*s = looseStrings{t}
		}
		return nil
	}
	for _, item := range list {
		if t := strings.TrimSpace(scalarText(item)); t != "" {
			*s = append(*s, t)
		}
	}
	return nil
}

// leadingIntRE finds the first integer in a string such as "7+ years".
var leadingIntRE = regexp.MustCompile(`-?\d+`)

// looseInt accepts an integer, a float (truncated) or a string holding a
// number. Anything else decodes to 0.
type looseInt int

func (n *looseInt) UnmarshalJSON(b []byte) error {
	*n = 0
	var f float64
	if json.Unmarshal(b, &f) == nil {
		if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Abs(f) < math.MaxInt32 {
			*n = looseInt(int(f))
		}
		return nil
	}
	var str string
	if json.Unmarshal(b, &str) != nil {
		return nil
	}
	if m := leadingIntRE.FindString(str); m != "" {
		var v int
		if json.Unmarshal([]byte(m), &v) == nil {
			*n = looseInt(v)
		}
	}
	return nil
}

// looseObjects accepts a list of objects (non-object elements dropped), a
// single object (one-element list) or null.
type looseObjects []json.RawMessage

func (o *looseObjects) UnmarshalJSON(b []byte) error {
	*o = nil
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '{' {
		*o = looseObjects{json.RawMessage(b)}
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	for _, item := range list {
		item = bytes.TrimSpace(item)
		if len(item) > 0 && item[0] == '{' {
			*o = append(*o, item)
		}
	}
	return nil
}

// scalarText renders a JSON string, number or bool as text; null, lists
// and objects render as "". Numbers keep their literal form ("75000.5").
func scalarText(b []byte) string {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return ""
	}
	switch b[0] {
	case '"':
		var s string
		if json.Unmarshal(b, &s) == nil {
			return s
		}
	case 't', 'f':
		var v bool
		if json.Unmarshal(b, &v) == nil {
			if v {
				return "true"
			}
			return "false"
		}
	case '[', '{', 'n':
		return ""
	default:
		var num json.Number
		if json.Unmarshal(b, &num) == nil {
			return num.String()
		}
	}
	return ""
}
