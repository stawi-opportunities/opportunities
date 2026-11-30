package recipe

import "testing"

// Label removes only the configured label: a value that merely contains a
// colon (a URL, a timestamp, another label) is kept whole.
func TestStripLabel(t *testing.T) {
	cases := []struct{ in, label, want string }{
		{"Employer: KCB Bank", "Employer", "KCB Bank"},
		{"employer :KCB Bank", "Employer", "KCB Bank"},
		{"Deadline: 04/12/2026", "Deadline", "04/12/2026"},
		{"https://x.example/job", "Employer", "https://x.example/job"},
		{"2026-11-30T00:00:00Z", "Deadline", "2026-11-30T00:00:00Z"},
		{"Location: Nairobi", "Employer", "Location: Nairobi"},
		{"Employers Union", "Employer", "Employers Union"},
	}
	for _, tc := range cases {
		if got := stripLabel(tc.in, tc.label); got != tc.want {
			t.Errorf("stripLabel(%q, %q) = %q, want %q", tc.in, tc.label, got, tc.want)
		}
	}
}

// A source whose value a transform cannot read (a placeholder) gives way
// to the next source instead of ending the field.
func TestEvaluateFallsThroughATransformError(t *testing.T) {
	pc, err := NewPageContext("https://x.example/jobs/1/a/job", `<html><head>
<script type="application/ld+json">{"@type":"JobPosting","jobLocation":[{"address":{"addressCountry":"UNAVAILABLE"}}]}</script>
<meta property="og:title" content="Consultant in Kigali | Careers at Rwanda"></head></html>`, nil)
	if err != nil {
		t.Fatal(err)
	}
	fx := FieldExtractor{From: []string{"json_ld", "meta"}, JSONPath: "$.jobLocation[0].address.addressCountry",
		Meta: "og:title", Transform: TransformList{"country_code"}}
	got, err := Evaluate(fx, pc)
	if err != nil || got != "RW" {
		t.Fatalf("Evaluate = %q, %v; want RW", got, err)
	}
	fx.From = []string{"json_ld"}
	if got, err := Evaluate(fx, pc); err == nil || got != "" {
		t.Fatalf("Evaluate with only the placeholder = %q, %v; want an error", got, err)
	}
}
