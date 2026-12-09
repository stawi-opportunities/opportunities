package applications

import (
	"errors"
	"testing"
)

func TestStageUpdateValidate(t *testing.T) {
	t.Parallel()
	st := func(s string) *SeekerStage { v := SeekerStage(s); return &v }
	ch := func(s string) *Channel { v := Channel(s); return &v }
	cases := []struct {
		name string
		u    StageUpdate
		ok   bool
	}{
		{"every stage", StageUpdate{Stage: st("hired")}, true},
		{"channel only", StageUpdate{Channel: ch("in_person")}, true},
		{"both", StageUpdate{Stage: st("responded"), Channel: ch("phone"), IfUnset: true}, true},
		{"nothing", StageUpdate{}, false},
		{"unknown stage", StageUpdate{Stage: st("promoted")}, false},
		{"state machine status", StageUpdate{Stage: st("submitted")}, false},
		{"empty stage", StageUpdate{Stage: st("")}, false},
		{"unknown channel", StageUpdate{Channel: ch("email")}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.u.Validate()
			if tc.ok && err != nil {
				t.Fatalf("want ok, got %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrInvalidStageUpdate) {
				t.Fatalf("want ErrInvalidStageUpdate, got %v", err)
			}
		})
	}
}

func TestStageOf_NeverMovedReadsAsApplied(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]SeekerStage{"": SeekerApplied, "phone screen": SeekerApplied, "offer": SeekerOffer} {
		if got := StageOf(in); got != want {
			t.Errorf("StageOf(%q) = %q, want %q", in, got, want)
		}
	}
}
