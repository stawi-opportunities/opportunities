package main

import (
	"context"
	"errors"
	"testing"

	cs "github.com/stawi-opportunities/opportunities/pkg/crawlsettings"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type fakeStore struct {
	rows []cs.Setting
	err  error
}

func (f *fakeStore) All(context.Context) ([]cs.Setting, error) { return f.rows, f.err }

// Until the settings store has been read once, reconcile and expiry only
// measure: the worker never hides listings on a guessed policy.
func TestPoliciesStayDryRunUntilTheStoreLoads(t *testing.T) {
	store := &fakeStore{err: errors.New("db down")}
	p := cs.NewProvider(store, cs.WithLookupEnv(func(string) (string, bool) { return "", false }))
	if err := p.Refresh(context.Background()); err == nil {
		t.Fatal("want refresh error")
	}
	if m := reconcilePolicyFunc(p)().Mode; m != jobqueue.ReconcileDryRun {
		t.Fatalf("reconcile mode before load: %s", m)
	}
	if m := expiryPolicyFunc(p)().Mode; m != jobqueue.ReconcileDryRun {
		t.Fatalf("expiry mode before load: %s", m)
	}

	store.err = nil
	store.rows = []cs.Setting{{Key: cs.KeyReconcileMaxRows, Value: "250"}, {Key: cs.KeyExpiryMode, Value: "off"}}
	if err := p.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	rp := reconcilePolicyFunc(p)()
	if rp.Mode != jobqueue.ReconcileEnforce || rp.MaxRows != 250 {
		t.Fatalf("reconcile after load: %+v", rp)
	}
	if m := expiryPolicyFunc(p)().Mode; m != jobqueue.ReconcileOff {
		t.Fatalf("expiry after load: %s", m)
	}
}
