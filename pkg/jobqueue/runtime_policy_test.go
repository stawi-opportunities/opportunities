package jobqueue

import (
	"testing"
	"time"
)

func TestStoreRuntimeFuncsWinAndAreReadEachTime(t *testing.T) {
	mode := UnpeeledPublish
	s := New(nil).WithUnpeeledMode(UnpeeledExcerpt).WithUnpeeledModeFunc(func() UnpeeledMode { return mode })
	if got := s.unpeeledMode(); got != UnpeeledPublish {
		t.Fatalf("func must win over the fixed mode, got %q", got)
	}
	mode = ""
	if got := s.unpeeledMode(); got != UnpeeledHold {
		t.Fatalf("empty mode means hold, got %q", got)
	}

	p := ReconcilePolicy{Mode: ReconcileDryRun, Grace: time.Hour, MaxFraction: 0.5, MaxRows: 10, MinRows: 1, MissedPasses: 3}
	s = New(nil).WithReconcilePolicy(DefaultReconcilePolicy()).WithReconcilePolicyFunc(func() ReconcilePolicy { return p })
	if got := s.reconcilePolicy(); got != p {
		t.Fatalf("func policy not used: %+v", got)
	}
	p = ReconcilePolicy{Mode: ReconcileOff}
	got := s.reconcilePolicy()
	d := DefaultReconcilePolicy()
	if got.Mode != ReconcileOff || got.MaxRows != d.MaxRows || got.MissedPasses != d.MissedPasses {
		t.Fatalf("change not picked up, or unset limits not defaulted: %+v", got)
	}
}
