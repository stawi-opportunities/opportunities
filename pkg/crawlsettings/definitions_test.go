package crawlsettings

import (
	"testing"
	"time"
)

func TestDefsAreValid(t *testing.T) {
	for _, d := range Defs() {
		if d.Key == "" || d.Env == "" || d.Group == "" || d.Label == "" || d.Description == "" {
			t.Errorf("%s: key, env, group, label and description are required", d.Key)
		}
		if len(d.Consumers) == 0 {
			t.Errorf("%s: no consumers", d.Key)
		}
		if d.Apply != ApplyLive && d.Apply != ApplyRestart {
			t.Errorf("%s: apply %q", d.Key, d.Apply)
		}
		norm, err := d.Normalize(d.Default)
		if err != nil {
			t.Errorf("%s: default %q does not validate: %v", d.Key, d.Default, err)
			continue
		}
		if norm != d.Default {
			t.Errorf("%s: default %q is not canonical (%q)", d.Key, d.Default, norm)
		}
	}
}

func TestConfirmSwitches(t *testing.T) {
	// The bulk-hide/expose switches must sit behind a confirmation.
	for _, k := range []string{KeyHowToApplyUnpeeledMode, KeyReconcileMode, KeyExpiryMode} {
		d, ok := Lookup(k)
		if !ok || !d.Confirm {
			t.Errorf("%s must require confirmation", k)
		}
	}
}

func TestNormalize(t *testing.T) {
	cases := []struct {
		key, in, want string
		wantErr       bool
	}{
		{KeyReconcileMode, " DRY_RUN ", "dry_run", false},
		{KeyReconcileMode, "delete", "", true},
		{KeyHowToApplyBackfillLimit, "200", "200", false},
		{KeyHowToApplyBackfillLimit, "201", "", true},
		{KeyHowToApplyBackfillLimit, "0", "", true},
		{KeyHowToApplyBackfillLimit, "2.5", "", true},
		{KeyHowToApplyBackfillLimit, "-1", "", true},
		{KeyReconcileMaxFraction, "0.25", "0.25", false},
		{KeyReconcileMaxFraction, "1.5", "", true},
		{KeyReconcileMaxFraction, "NaN", "", true},
		{KeyReconcileMaxFraction, "Inf", "", true},
		{KeyReconcileGrace, "2d", "", true},
		{KeyReconcileGrace, "36h", "36h", false},
		{KeyReconcileGrace, "90m", "1h30m", false},
		{KeyReconcileGrace, "0", "0s", false},
		{KeyReconcileGrace, "721h", "", true},
		{KeyExpiryInterval, "30s", "", true},
		{KeyHowToApplyBackfillInterval, "0s", "0s", false},
		{KeyCrawlHostInterval, "100ms", "", true},
		{"nope", "1", "", true},
	}
	for _, c := range cases {
		d, ok := Lookup(c.key)
		if !ok {
			if !c.wantErr {
				t.Errorf("%s: unknown key", c.key)
			}
			continue
		}
		got, err := d.Normalize(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("%s %q: err = %v, wantErr %v", c.key, c.in, err, c.wantErr)
			continue
		}
		if got != c.want {
			t.Errorf("%s %q = %q, want %q", c.key, c.in, got, c.want)
		}
	}
}

func TestDurationDefaultsAreCanonical(t *testing.T) {
	d, _ := Lookup(KeyReconcileGrace)
	if _, err := time.ParseDuration(d.Default); err != nil {
		t.Fatal(err)
	}
}
