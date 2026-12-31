package applications

import (
	"strings"
	"testing"
)

func TestGenerateOfferGuidance_GroundedAndDisclaimer(t *testing.T) {
	in := OfferInput{
		JobTitle: "Data Analyst", Employer: "Acme Ltd", BaseSalary: "180000",
		Currency: "KES", StartDate: "1 March 2027", Benefits: "Medical cover",
	}
	g := GenerateOfferGuidance(in)
	if !strings.Contains(strings.ToLower(g.Disclaimer), "not legal or financial advice") {
		t.Fatalf("disclaimer = %q", g.Disclaimer)
	}
	joined := ""
	for _, f := range g.Facts {
		joined += f.Label + ": " + f.Value + "\n"
	}
	if !strings.Contains(joined, "KES 180000") || !strings.Contains(joined, "1 March 2027") {
		t.Fatalf("facts missing recorded offer details: %s", joined)
	}
	if !strings.Contains(strings.Join(g.Missing, "\n"), "Equity was not entered") {
		t.Fatalf("missing = %v", g.Missing)
	}
	if !strings.Contains(g.Script, "KES 180000") || !strings.Contains(g.Script, "1 March 2027") {
		t.Fatalf("script not grounded: %s", g.Script)
	}
	if !strings.Contains(g.MarketDataNote, "does not invent a range") {
		t.Fatalf("market note = %q", g.MarketDataNote)
	}
	if len(g.TypicallyNegotiable) == 0 || len(g.UsuallyFixed) == 0 || len(g.QuestionsToAsk) == 0 {
		t.Fatalf("guidance sections incomplete: %+v", g)
	}
}

func TestGenerateOfferDrafts_NoInventedFacts(t *testing.T) {
	in := OfferInput{JobTitle: "Data Analyst", Employer: "Acme Ltd"}
	for _, kind := range []string{"accept", "negotiate", "decline"} {
		d := GenerateOfferDraft(kind, in)
		if d.Kind != "offer_"+kind {
			t.Errorf("kind = %q", d.Kind)
		}
		if !strings.Contains(d.Subject, "Data Analyst") || !strings.Contains(d.Body, "Acme Ltd") {
			t.Errorf("%s draft not grounded: %q / %s", kind, d.Subject, d.Body)
		}
		if !strings.Contains(d.Body, "[Your name]") {
			t.Errorf("%s draft lacks signature placeholder: %s", kind, d.Body)
		}
		if kind == "accept" && !strings.Contains(d.Body, "[your confirmed start date]") {
			t.Errorf("accept draft should not invent start date: %s", d.Body)
		}
		if kind == "decline" && strings.Contains(d.Body, "salary") {
			t.Errorf("decline draft should not invent salary reason: %s", d.Body)
		}
	}
	neg := GenerateOfferDraft("negotiate", OfferInput{JobTitle: "Data Analyst", Employer: "Acme Ltd", BaseSalary: "100", Currency: "USD"})
	if !strings.Contains(neg.Body, "USD 100") || !strings.Contains(neg.Body, "[your proposed figure]") {
		t.Fatalf("negotiate draft not grounded/placeholder: %s", neg.Body)
	}
}
