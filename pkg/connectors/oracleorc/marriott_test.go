package oracleorc

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Marriott's career site (careers.marriott.com fronts ejwl CX, 12,389
// requisitions worldwide on 2026-12-02) is seeded one source per market
// country through the site's own location facet, so a pass lists only that
// country (here Uganda's 45, recorded) and stays under the 3,000-row cap.
// Every row is in the market and the recorded detail maps to a listing;
// with no legal employer on the requisition, the employer is the source
// name. The whole list read and every detail answered: complete.
func TestMarriottUgandaBoardOnRecordedResponses(t *testing.T) {
	list, err := os.ReadFile("testdata/marriott-ug-list.json")
	require.NoError(t, err)
	var page listResponse
	require.NoError(t, json.Unmarshal(list, &page))
	rows := page.Items[0].RequisitionList
	require.Len(t, rows, 45)
	require.Equal(t, 45, *page.Items[0].TotalJobsCount)
	for _, r := range rows {
		in, _ := marketStatus(r)
		assert.Truef(t, in, "%s %s", r.ID, r.PrimaryLocation)
	}

	raw, err := os.ReadFile("testdata/marriott-ug-detail.json")
	require.NoError(t, err)
	var d struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &d))
	f := &fakeORC{t: t, detail: d.Items[0], uas: map[string]bool{}, rows: rows}
	const site = "https://ejwl.fa.us2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX"
	src := domain.Source{BaseURL: site + "?locationId=300000000298145", Name: "Marriott International"}
	it := newConnector(f).Crawl(context.Background(), src)
	got := drain(context.Background(), it, 20)
	require.NoError(t, it.Err())
	require.Len(t, got, 45)
	complete, reason := connectors.Completeness(it)
	assert.True(t, complete, "the country's whole list and every detail read: %s", reason)
	var j domain.ExternalOpportunity
	for _, g := range got {
		if g.ExternalID == "26157583" {
			j = g
		}
	}
	assert.Equal(t, "Multi-Property Director of Rooms", j.Title)
	assert.Equal(t, "Marriott International", j.IssuingEntity)
	assert.Equal(t, site+"/job/26157583", j.ApplyURL)
	require.NotNil(t, j.AnchorLocation)
	assert.Equal(t, "UG", j.AnchorLocation.Country)
	assert.Greater(t, len(j.Description), 1000)
	require.NotNil(t, j.PostedAt)
	assert.Equal(t, "2026-12-02", j.PostedAt.Format("2006-01-02"))
}
