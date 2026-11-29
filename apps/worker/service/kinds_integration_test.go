//go:build integration

package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Every kind runs the whole ingest path (crawl accept → queue → worker →
// catalog) and lands with its kind, its category and its kind attributes.
func TestIngest_EveryKindLandsInTheCatalog(t *testing.T) {
	ctx := context.Background()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: testhelpers.PostgresContainer(t, ctx)}), &gorm.Config{})
	require.NoError(t, err)
	store := jobqueue.New(func(context.Context, bool) *gorm.DB { return g })
	_, file, _, _ := runtime.Caller(0)
	reg, err := opportunity.LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "..", "definitions", "opportunity-kinds"))
	require.NoError(t, err)

	deadline := time.Now().UTC().AddDate(0, 2, 0).Truncate(time.Second)
	desc := "A long enough description of this opportunity for the verify gate to accept it fully."
	cases := []struct {
		kind, title, category, attr, attrValue string
		opp                                    domain.ExternalOpportunity
	}{
		{"scholarship", "DAAD Masters Scholarship", "stem", "field_of_study", "Computer Science",
			domain.ExternalOpportunity{Deadline: &deadline}},
		{"tender", "Supply of ICT Equipment", "it", "procurement_domain", "ICT",
			domain.ExternalOpportunity{Deadline: &deadline, AnchorLocation: &domain.Location{Country: "KE"}}},
		{"deal", "50% off annual SaaS subscription", "subscriptions", "expiry", "2027-01-31", domain.ExternalOpportunity{}},
		{"funding", "Seed Grant", "climate", "focus_area", "Climate adaptation", domain.ExternalOpportunity{Deadline: &deadline}},
		{"job", "Senior Accountant", "finance", "", "", domain.ExternalOpportunity{}},
	}
	for i, c := range cases {
		src := &domain.Source{Type: domain.SourceGenericHTML, Country: "KE", Kinds: []string{c.kind}}
		src.ID = "src-" + c.kind
		opp := c.opp
		opp.Title, opp.Description, opp.IssuingEntity = c.title, desc, "Issuer"
		opp.ApplyURL = "https://board.example.com/" + c.kind + "/1"
		if c.attr != "" {
			opp.Attributes = map[string]any{c.attr: c.attrValue}
		}
		res := crawlaccept.Accept(crawlaccept.Input{Opp: opp, Source: src, Kinds: reg})
		require.Nil(t, res.Rejected, c.kind)
		body, mErr := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicVariantsIngested, *res.Accepted))
		require.NoError(t, mErr)
		require.NoError(t, store.Enqueue(ctx, jobqueue.EnqueueRequest{
			VariantID: res.Accepted.VariantID, SourceID: src.ID, IdempotencyKey: "k" + string(rune('0'+i)), Payload: body,
		}))
	}
	require.NoError(t, NewPostgresProcessor(store, "w", 10, 1, time.Second, time.Minute, 3).drain(ctx))

	for _, c := range cases {
		var row struct {
			Kind  string
			Slug  string
			Attrs string
		}
		require.NoError(t, g.Raw(`SELECT kind, slug, attributes::text AS attrs FROM opportunities WHERE source_id = ?`, "src-"+c.kind).Scan(&row).Error)
		require.Equal(t, c.kind, row.Kind)
		var attrs map[string]any
		require.NoError(t, json.Unmarshal([]byte(row.Attrs), &attrs))
		require.Equal(t, []any{c.category}, attrs["categories"], c.kind)
		if c.attr != "" {
			require.Equal(t, c.attrValue, attrs[c.attr], c.kind)
		}
	}
}
