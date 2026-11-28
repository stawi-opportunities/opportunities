package extraction

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Models drift from the requested schema: numbers where strings were asked
// for, strings where numbers were asked for, null, a scalar instead of a
// list, or an object instead of a list. None of that may fail the whole CV
// (the upload used to return 422 structure_failed).
func TestParseCVResponse_ToleratesModelTypeDrift(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		check func(t *testing.T, f *CVFields)
	}{
		{
			name: "salary as numbers",
			raw:  `{"name":"Jane","salary_min":50000,"salary_max":75000.5,"currency":"USD"}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "salary_min", f.SalaryMin, "50000")
				eq(t, "salary_max", f.SalaryMax, "75000.5")
			},
		},
		{
			name: "salary as numeric strings stays",
			raw:  `{"salary_min":"40k","salary_max":"60,000"}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "salary_min", f.SalaryMin, "40k")
				eq(t, "salary_max", f.SalaryMax, "60,000")
			},
		},
		{
			name:  "years_experience as string, float, and with suffix",
			raw:   `{"years_experience":"7+ years"}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "years", f.YearsExperience, 7) },
		},
		{
			name:  "years_experience as float",
			raw:   `{"years_experience":4.6}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "years", f.YearsExperience, 4) },
		},
		{
			name:  "years_experience out of range is dropped",
			raw:   `{"years_experience":2021}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "years", f.YearsExperience, 0) },
		},
		{
			name: "nulls everywhere",
			raw: `{"name":null,"email":null,"emails":null,"phone":null,"years_experience":null,
			       "strong_skills":null,"work_history":null,"education_history":null,"salary_min":null}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "name", f.Name, "")
				eq(t, "years", f.YearsExperience, 0)
				eq(t, "salary_min", f.SalaryMin, "")
				if len(f.WorkHistory) != 0 || len(f.StrongSkills) != 0 {
					t.Fatalf("null lists must decode empty: %+v", f)
				}
			},
		},
		{
			name: "phone as number and phones as scalar",
			raw:  `{"phone":254712345678,"phones":"+254 700 111 222"}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "phone", f.Phone, "254712345678")
				eq(t, "phones", f.Phones, []string{"+254 700 111 222", "254712345678"})
			},
		},
		{
			name: "list elements of mixed scalar types",
			raw:  `{"strong_skills":["Go",3,true,null,{"x":1},"SQL"],"languages":"English"}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "strong_skills", f.StrongSkills, []string{"Go", "3", "true", "SQL"})
				eq(t, "languages", f.Languages, []string{"English"})
			},
		},
		{
			name: "string field given a list",
			raw:  `{"bio":["Backend engineer.","Loves Go."],"location":["Nairobi","Kenya"]}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "bio", f.Bio, "Backend engineer. Loves Go.")
				eq(t, "location", f.Location, "Nairobi, Kenya")
			},
		},
		{
			name: "work_history as single object with numeric dates",
			raw:  `{"work_history":{"company":"Acme","title":"Engineer","start_date":2019,"end_date":"present","summary":null}}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "work_history", f.WorkHistory, []WorkHistoryEntry{
					{Company: "Acme", Title: "Engineer", StartDate: "2019", EndDate: "present"},
				})
			},
		},
		{
			name: "education_history with numeric years and junk elements",
			raw:  `{"education_history":[{"school":"UoN","degree":"BSc","field":"CS","start_date":2014,"end_date":2018},"junk",7]}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "education_history", f.EducationHistory, []EducationEntry{
					{School: "UoN", Degree: "BSc", Field: "CS", StartDate: "2014", EndDate: "2018"},
				})
				if f.Education == "" {
					t.Fatal("education summary must be derived")
				}
			},
		},
		{
			name:  "remote_preference outside the enum is dropped",
			raw:   `{"remote_preference":"open to anything"}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "remote_preference", f.RemotePreference, "") },
		},
		{
			name:  "remote_preference is case-normalised",
			raw:   `{"remote_preference":" Remote "}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "remote_preference", f.RemotePreference, "remote") },
		},
		{
			name: "list given for the single email and phone spills into the lists",
			raw:  `{"email":["Jane@Example.com","jane.alt@example.org"],"phone":["+254 712 345 678","2021-2026","+254 700 111 222 ext 5"]}`,
			check: func(t *testing.T, f *CVFields) {
				eq(t, "email", f.Email, "jane@example.com")
				eq(t, "emails", f.Emails, []string{"jane.alt@example.org", "jane@example.com"})
				eq(t, "phone", f.Phone, "+254 712 345 678")
				eq(t, "phones", f.Phones, []string{"+254 700 111 222", "+254 712 345 678"})
			},
		},
		{
			name:  "currency must be a 3-letter code",
			raw:   `{"currency":"Kenyan shillings"}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "currency", f.Currency, "") },
		},
		{
			name:  "currency symbol is dropped",
			raw:   `{"currency":"$"}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "currency", f.Currency, "") },
		},
		{
			name: "fenced JSON",
			raw:  "```json\n{\"name\":\"Jane\",\"salary_min\":1}\n```",
			check: func(t *testing.T, f *CVFields) {
				eq(t, "name", f.Name, "Jane")
				eq(t, "salary_min", f.SalaryMin, "1")
			},
		},
		{
			name:  "unknown fields ignored",
			raw:   `{"name":"Jane","hobbies":["chess"],"age":30}`,
			check: func(t *testing.T, f *CVFields) { eq(t, "name", f.Name, "Jane") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := parseCVResponse(tc.raw)
			if err != nil {
				t.Fatalf("parseCVResponse: %v", err)
			}
			normalizeCVFields(f)
			tc.check(t, f)
		})
	}
}

// Output that is not a JSON object at all is still a real failure.
func TestParseCVResponse_RejectsNonObjectOutput(t *testing.T) {
	for _, raw := range []string{"", "   ", "not json", `["a","b"]`, `"just a string"`, `{"name":`} {
		t.Run(raw, func(t *testing.T) {
			if _, err := parseCVResponse(raw); err == nil {
				t.Fatalf("parseCVResponse(%q) = nil error, want failure", raw)
			}
		})
	}
}

func eq(t *testing.T, field string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %#v, want %#v", field, got, want)
	}
}

// End to end through the OpenAI-compatible chat client: a model reply with
// numeric salaries, a string years_experience and a year-range "phone"
// still yields CV fields.
func TestExtractCV_DriftedModelReplySucceeds(t *testing.T) {
	reply := `{"name":"Jane Doe","email":"jane@example.com","phone":"2021-2026","phones":["+254 712 345 678",254700111222],` +
		`"years_experience":"6 years","salary_min":50000,"salary_max":null,"currency":"usd",` +
		`"work_history":[{"company":"Acme","title":"Engineer","start_date":2021,"end_date":"present"}]}`
	body, err := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": reply}}}})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	e := New(Config{BaseURL: srv.URL, Model: "m"})
	f, err := e.ExtractCV(context.Background(), "Jane Doe CV text")
	if err != nil {
		t.Fatalf("ExtractCV: %v", err)
	}
	eq(t, "name", f.Name, "Jane Doe")
	eq(t, "years", f.YearsExperience, 6)
	eq(t, "salary_min", f.SalaryMin, "50000")
	eq(t, "currency", f.Currency, "USD")
	eq(t, "phone", f.Phone, "+254 712 345 678")
	eq(t, "phones", f.Phones, []string{"+254 712 345 678", "254700111222"})
	eq(t, "work_history", f.WorkHistory, []WorkHistoryEntry{{Company: "Acme", Title: "Engineer", StartDate: "2021", EndDate: "present"}})
}
