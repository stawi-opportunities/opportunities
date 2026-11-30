package workday

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// recordedBoard answers a Workday board's list and detail calls with
// recorded responses.
type recordedBoard struct {
	list, detail []byte
	listPath     string
	detailPrefix string
}

func (b recordedBoard) Do(req *http.Request) (*http.Response, error) {
	ok := func(body []byte) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	}
	switch {
	case req.Method == http.MethodPost && req.URL.Path == b.listPath:
		return ok(b.list)
	case req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, b.detailPrefix):
		return ok(b.detail)
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

// Diageo's board (2026-11-30, the Kenya facet of the real list and the
// real posting): its Kenyan roles are East African Breweries' (Kenya
// Breweries Ltd in Nairobi), mapped onto a Kenyan listing on the board's
// own apply URL.
func TestDiageoBoardMapsAKenyaBreweriesPosting(t *testing.T) {
	list, err := os.ReadFile("testdata/diageo-kenya-jobs.json")
	require.NoError(t, err)
	detail, err := os.ReadFile("testdata/diageo-job.json")
	require.NoError(t, err)
	b := recordedBoard{list: list, detail: detail,
		listPath: "/wday/cxs/diageo/Diageo_Careers/jobs", detailPrefix: "/wday/cxs/diageo/Diageo_Careers/job/"}
	c := New(httpx.NewClientFromDoer(b, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), domain.Source{BaseURL: "https://diageo.wd3.myworkdayjobs.com/Diageo_Careers", Name: "Diageo"})
	got := drain(context.Background(), it, 3)
	require.NoError(t, it.Err())
	require.Len(t, got, 1)
	j := got[0]
	assert.Equal(t, "Join Our 2027 Internship Program (Opportunities from January – March)", j.Title)
	assert.Equal(t, "Kenya Breweries Ltd", j.IssuingEntity)
	require.NotNil(t, j.AnchorLocation)
	assert.Equal(t, "KE", j.AnchorLocation.Country)
	assert.True(t, strings.HasPrefix(j.ApplyURL, "https://diageo.wd3.myworkdayjobs.com/Diageo_Careers/job/"), j.ApplyURL)
	require.NotNil(t, j.Deadline)
	assert.Equal(t, "2026-12-04", j.Deadline.Format("2006-01-02"))
	assert.True(t, connectors.Exhausted(it))
}
