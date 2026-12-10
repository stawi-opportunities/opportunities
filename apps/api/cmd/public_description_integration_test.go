//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/redact"
)

// leftoverDigits is a run of 7+ digits: what a missed phone number leaves.
var leftoverDigits = regexp.MustCompile(`\d(?:[\s().\-]?\d){6,}`)

// Job posts never reveal contacts or how to apply, whatever state the model
// peel is in and whatever HOW_TO_APPLY_UNPEELED_MODE published: every peel
// state is served through the real detail, search and latest handlers from
// Postgres, and no response body carries a contact detail.
func TestPublicReads_NoContactsInAnyPeelState(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	const raw = "<p>House help needed in Kilimani, live-in, Sundays off. Call 0722 123 456 or +254 733 654 321.</p>" +
		"<p>Nigeria office: +234 803 123 4567. South Africa: 082 123 4567.</p>" +
		"<h3>How to apply</h3><p>Send your CV to jobs@acme.co.ke or WhatsApp https://wa.me/254712345678</p>"
	rows := []struct {
		slug, desc, rawText, how, mark string
		wantHas                        bool
	}{
		// publish mode, new listing: raw text public, no marker.
		{slug: "nomark", desc: raw, wantHas: true},
		// hold mode: placeholder public, raw text private.
		{slug: "pending-hold", desc: jobqueue.HeldPlaceholder, rawText: raw, mark: jobqueue.PeelPending},
		// excerpt mode: the opening, which can hold a number.
		{slug: "pending-excerpt", desc: jobqueue.ExcerptHTML(raw), rawText: raw, mark: jobqueue.PeelPending, wantHas: true},
		// publish mode, pending: raw text public.
		{slug: "pending-publish", desc: raw, rawText: raw, mark: jobqueue.PeelPending, wantHas: true},
		// edited after a peel, publish mode: new raw text public.
		{slug: "stale", desc: raw, rawText: raw, how: "Email jobs@acme.co.ke", mark: jobqueue.PeelStale, wantHas: true},
		// given up: legacy raw text, or the excerpt of a held row.
		{slug: "failed", desc: raw, mark: jobqueue.PeelFailed, wantHas: true},
		{slug: "failed-excerpt", desc: jobqueue.ExcerptHTML(raw), rawText: raw, mark: jobqueue.PeelFailed, wantHas: true},
		// peeled, but the model let a number through: still masked.
		{slug: "ok-leaky", desc: "<p>House help needed. Call 0722 123 456.</p>", how: "Email jobs@acme.co.ke", mark: jobqueue.PeelOK, wantHas: true},
		{slug: "none-leaky", desc: "<p>House help needed. Call 0722 123 456.</p>", mark: jobqueue.PeelNone},
	}
	for _, r := range rows {
		attrs := map[string]any{}
		if r.mark != "" {
			attrs[jobqueue.PeelMarkKey] = r.mark
		}
		a, err := json.Marshal(attrs)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, description, description_raw, how_to_apply, issuing_entity, country,
			 apply_url, posted_at, status, attributes)
			VALUES ('c-'||$1::text, $1::text, 'job', 'House help '||$1::text, $2, NULLIF($3,''), NULLIF($4,''), 'Acme', 'KE',
			 'https://x.test/'||$1::text, now(), 'active', $5::jsonb)`,
			r.slug, r.desc, r.rawText, r.how, string(a))
		require.NoError(t, err)
	}

	assertNoContact := func(t *testing.T, what, body string) {
		t.Helper()
		// Every string the body carries but timestamps, decoded.
		var v any
		require.NoError(t, json.Unmarshal([]byte(body), &v))
		var b strings.Builder
		var walk func(key string, v any)
		walk = func(key string, v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, e := range x {
					walk(k, e)
				}
			case []any:
				for _, e := range x {
					walk(key, e)
				}
			case string:
				if !strings.HasSuffix(key, "_at") && key != "deadline" {
					b.WriteString(x + "\n")
				}
			}
		}
		walk("", v)
		text := b.String()
		require.Falsef(t, redact.HasContact(text), "%s holds a contact detail: %s", what, text)
		require.Emptyf(t, leftoverDigits.FindString(text), "%s holds a phone-like digit run: %s", what, text)
		for _, f := range []string{"jobs@acme.co.ke", "wa.me", "acme.co.ke"} {
			require.NotContainsf(t, text, f, "%s", what)
		}
	}

	detail := jobByIDHandler(jm)
	for _, r := range rows {
		t.Run("detail/"+r.slug, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+r.slug, nil)
			req.SetPathValue("id", r.slug)
			rec := httptest.NewRecorder()
			detail(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assertNoContact(t, "detail "+r.slug, rec.Body.String())
			var body map[string]any
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			require.Equal(t, r.wantHas, body["has_how_to_apply"], "has_how_to_apply")
			if r.mark != jobqueue.PeelOK && r.mark != jobqueue.PeelNone {
				require.NotContains(t, body["description"], "How to apply")
			}
		})
	}

	for name, h := range map[string]http.HandlerFunc{
		"/api/search?limit=50": searchHandler(jm, nil, nil),
		"/api/latest?limit=50": latestHandler(jm),
	} {
		t.Run("list"+name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, name, nil)
			rec := httptest.NewRecorder()
			h(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "House help needed", "the listings are served")
			assertNoContact(t, name, rec.Body.String())
		})
	}
}
