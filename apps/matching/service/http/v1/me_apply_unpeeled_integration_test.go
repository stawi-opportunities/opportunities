//go:build integration

package v1_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A listing the model peel has not handled shows its contacts to no one
// publicly (the api peels it deterministically); subscribers still get them
// from the original text on the apply view.
func TestApplyDetails_UnpeeledListingGivesSubscribersTheOriginalContacts(t *testing.T) {
	ctx := context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, ctx)
	const raw = "<p>House help needed in Kilimani. Must cook and clean. Call 0722 123 456.</p><h3>How to apply</h3><p>Send your CV to jobs@acme.co.ke</p>"
	rows := []struct {
		id, desc, raw, how, mark string
		want                     []string
		wantEmpty                bool
	}{
		// publish mode: raw text in the description, no marker.
		{id: "nomark", desc: raw, want: []string{"0722 123 456", "jobs@acme.co.ke"}},
		// held: placeholder public, raw text private.
		{id: "pending", desc: "<p>Details coming shortly.</p>", raw: raw, mark: "pending", want: []string{"0722 123 456", "jobs@acme.co.ke"}},
		{id: "failed", desc: raw, mark: "failed", want: []string{"0722 123 456", "jobs@acme.co.ke"}},
		{id: "stale", desc: "<p>House help needed.</p>", raw: raw, how: "", mark: "stale", want: []string{"jobs@acme.co.ke"}},
		// peeled: the stored instructions, as before.
		{id: "ok", desc: "<p>House help needed.</p>", how: "Email jobs@acme.co.ke", mark: "ok", want: []string{"Email jobs@acme.co.ke"}},
		// peeled, no instructions: nothing is made up.
		{id: "none", desc: "<p>House help needed in Kilimani.</p>", mark: "none", wantEmpty: true},
	}
	for _, r := range rows {
		_, err := owner.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, description, description_raw, how_to_apply, apply_url, status, hidden, attributes)
			VALUES ($1::varchar(20), $1::text, 'job', 'House help', $2, NULLIF($3,''), NULLIF($4,''), 'https://apply.test/'||$1::text, 'active', false,
			        CASE WHEN $5 = '' THEN '{}'::jsonb ELSE jsonb_build_object('how_to_apply_peel', $5::text) END)`,
			r.id, r.desc, r.raw, r.how, r.mark)
		require.NoError(t, err)
	}
	store := &v1.SQLApplyDetails{DB: app}
	for _, r := range rows {
		t.Run(r.id, func(t *testing.T) {
			_, _, _, how, err := store.GetApplyDetails(ctx, r.id)
			require.NoError(t, err)
			if r.wantEmpty {
				require.Empty(t, how)
				return
			}
			for _, w := range r.want {
				require.Contains(t, how, w)
			}
		})
	}
}
