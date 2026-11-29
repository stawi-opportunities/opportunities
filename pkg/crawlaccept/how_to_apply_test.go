package crawlaccept

import (
	"context"
	"errors"
	"strings"
	"testing"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type fakePeeler struct {
	clean, how string
	err        error
	calls      int
}

func (f *fakePeeler) PeelHowToApply(_ context.Context, _, _, _ string) (string, string, error) {
	f.calls++
	return f.clean, f.how, f.err
}

func TestPeelAccepted_SetsHowToApply(t *testing.T) {
	body := strings.Repeat("Public role details go here. ", 8)
	p := &eventsv1.VariantIngestedV1{
		Title: "Eng", Kind: "job",
		Attributes: map[string]any{"description": body + "\nEmail apply@x.test"},
	}
	fp := &fakePeeler{clean: "Public only", how: "Email apply@x.test"}
	if err := PeelAccepted(context.Background(), p, fp); err != nil {
		t.Fatal(err)
	}
	if p.HowToApply != "Email apply@x.test" {
		t.Fatalf("HowToApply=%q", p.HowToApply)
	}
	if p.Attributes["description"] != "Public only" {
		t.Fatalf("desc=%v", p.Attributes["description"])
	}
	if fp.calls != 1 {
		t.Fatalf("calls=%d", fp.calls)
	}
}

func TestPeelAccepted_SkipsWhenAlreadySet(t *testing.T) {
	p := &eventsv1.VariantIngestedV1{
		HowToApply: "already",
		Attributes: map[string]any{"description": strings.Repeat("x", 100)},
	}
	fp := &fakePeeler{clean: "n", how: "y"}
	_ = PeelAccepted(context.Background(), p, fp)
	if fp.calls != 0 {
		t.Fatal("should not peel when HowToApply set")
	}
	if p.HowToApply != "already" {
		t.Fatal(p.HowToApply)
	}
}

func TestPeelAccepted_FailOpen(t *testing.T) {
	body := strings.Repeat("Public role details go here. ", 8)
	p := &eventsv1.VariantIngestedV1{
		Attributes: map[string]any{"description": body},
	}
	fp := &fakePeeler{err: errors.New("llm down")}
	err := PeelAccepted(context.Background(), p, fp)
	if err == nil {
		t.Fatal("expected error from peeler")
	}
	// Caller decides fail-open; payload unchanged.
	if p.HowToApply != "" {
		t.Fatal(p.HowToApply)
	}
}

func TestPeelInline(t *testing.T) {
	body := strings.Repeat("Public role details go here. ", 8) + "\nEmail apply@x.test"
	tests := []struct {
		name      string
		enabled   bool
		peeler    *fakePeeler
		wantCalls int
		wantHow   string
		wantDesc  string
		wantErr   bool
	}{
		{name: "off: no inference call, payload untouched", enabled: false,
			peeler: &fakePeeler{clean: "Public only", how: "Email apply@x.test"}, wantCalls: 0, wantDesc: body},
		{name: "on: peels", enabled: true,
			peeler: &fakePeeler{clean: "Public only", how: "Email apply@x.test"}, wantCalls: 1, wantHow: "Email apply@x.test", wantDesc: "Public only"},
		{name: "on: peel error leaves payload untouched", enabled: true,
			peeler: &fakePeeler{err: errors.New("inference timeout")}, wantCalls: 1, wantDesc: body, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := &eventsv1.VariantIngestedV1{Title: "Eng", Kind: "job", Attributes: map[string]any{"description": body}}
			err := PeelInline(context.Background(), p, tc.peeler, tc.enabled)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.peeler.calls != tc.wantCalls {
				t.Fatalf("peel calls = %d, want %d", tc.peeler.calls, tc.wantCalls)
			}
			if p.HowToApply != tc.wantHow {
				t.Fatalf("HowToApply = %q, want %q", p.HowToApply, tc.wantHow)
			}
			if p.Attributes["description"] != tc.wantDesc {
				t.Fatalf("description = %v", p.Attributes["description"])
			}
		})
	}
}

func TestPeelInline_NilPeelerIsANoOp(t *testing.T) {
	p := &eventsv1.VariantIngestedV1{Attributes: map[string]any{"description": strings.Repeat("x", 200)}}
	if err := PeelInline(context.Background(), p, nil, true); err != nil {
		t.Fatal(err)
	}
}
