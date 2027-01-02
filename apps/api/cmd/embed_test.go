package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCompanyIDAndAccent(t *testing.T) {
	t.Parallel()
	ids := []struct {
		id   string
		want bool
	}{
		{id: "dc6h9ujfukkqbc4s8a2g", want: true},
		{id: "c" + strings.Repeat("a", 20), want: true},
		{id: "550e8400-e29b-41d4-a716-446655440000", want: true},
		{id: "Stawi_1", want: true},
		{id: "", want: false},
		{id: "../etc", want: false},
		{id: "has space", want: false},
		{id: "a/b", want: false},
		{id: strings.Repeat("a", 81), want: false},
		{id: "-leading", want: false},
	}
	for _, tc := range ids {
		t.Run("id "+tc.id, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, validCompanyID(tc.id))
		})
	}

	accents := []struct {
		raw, want string
	}{
		{raw: "", want: defaultEmbedAccent},
		{raw: "#0F8534", want: "#0f8534"},
		{raw: "#abc", want: "#abc"},
		{raw: "red", want: defaultEmbedAccent},
		{raw: "#0f8534;background:url(https://evil.test)", want: defaultEmbedAccent},
		{raw: "expression(alert(1))", want: defaultEmbedAccent},
		{raw: "#12", want: defaultEmbedAccent},
		{raw: "#gggggg", want: defaultEmbedAccent},
	}
	for _, tc := range accents {
		t.Run("accent "+tc.raw, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, embedAccent(tc.raw))
		})
	}
}

func TestSafeHTTPURLAndEmploymentLabel(t *testing.T) {
	t.Parallel()
	urls := []struct {
		raw, want string
	}{
		{raw: "https://stawicv.com/jobs/eng/#apply", want: "https://stawicv.com/jobs/eng/#apply"},
		{raw: " http://localhost:1313/jobs/eng/ ", want: "http://localhost:1313/jobs/eng/"},
		{raw: "javascript:alert(1)", want: ""},
		{raw: "data:text/html,hi", want: ""},
		{raw: "/jobs/eng/", want: ""},
		{raw: "https://user:secret@stawicv.com/jobs/eng/", want: ""},
		{raw: "", want: ""},
	}
	for _, tc := range urls {
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, safeHTTPURL(tc.raw))
		})
	}

	labels := []struct{ raw, want string }{
		{raw: "full_time", want: "Full-time"},
		{raw: "Full-Time", want: "Full-time"},
		{raw: "part time", want: "Part-time"},
		{raw: "casual", want: "Casual"},
		{raw: "job", want: ""},
		{raw: "not a type", want: ""},
		{raw: "", want: ""},
	}
	for _, tc := range labels {
		t.Run("type "+tc.raw, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, employmentLabel(tc.raw))
		})
	}
}

type embedStub struct {
	page  companyJobPage
	err   error
	gotID string
	limit int
}

func (s *embedStub) ListCompanyJobs(ctx context.Context, companyID string, limit int) (companyJobPage, error) {
	if err := ctx.Err(); err != nil {
		return companyJobPage{}, err
	}
	s.gotID, s.limit = companyID, limit
	if s.err != nil {
		return companyJobPage{}, s.err
	}
	return s.page, nil
}

func embedMux(l companyJobLister) *http.ServeMux {
	mux := http.NewServeMux()
	registerEmbed(mux, l)
	return mux
}

func TestCompanyJobs_PublicFieldsCacheAndCORS(t *testing.T) {
	t.Parallel()
	stub := &embedStub{page: companyJobPage{
		Company:  "Stawi Labs Limited",
		Verified: true,
		Jobs: []storedCompanyJob{
			{
				ID: "job-live", Title: "Engineer <script>alert(1)</script>",
				Location: "Nairobi", Remote: true, EmploymentType: "full_time",
				PostedAt: time.Date(2026, 3, 2, 15, 4, 5, 0, time.UTC),
				ApplyURL: "https://stawicv.com/jobs/engineer/#apply",
			},
			{ID: "job-bad", Title: "Skip me", ApplyURL: "javascript:alert(1)"},
			{ID: "job-rel", Title: "Relative", ApplyURL: "/jobs/relative/"},
		},
	}}
	mux := embedMux(stub)
	req := httptest.NewRequest(http.MethodGet, "/api/companies/dc6h9ujfukkqbc4s8a2g/jobs", nil)
	req.Header.Set("Origin", "https://stawi.org")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"), "a public embed must not opt into cookies")
	require.Empty(t, rec.Header().Get("Content-Security-Policy"), "the JSON route is not an iframe document")
	require.Contains(t, rec.Header().Get("Cache-Control"), "public")
	require.Contains(t, rec.Header().Get("Cache-Control"), "s-maxage=60")
	require.Equal(t, "dc6h9ujfukkqbc4s8a2g", stub.gotID)
	require.Equal(t, embedJobLimit, stub.limit)

	var body companyJobsResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "dc6h9ujfukkqbc4s8a2g", body.CompanyID)
	require.Equal(t, "Stawi Labs Limited", body.Company)
	require.True(t, body.Verified)
	require.Len(t, body.Jobs, 1)
	require.Equal(t, "job-live", body.Jobs[0].ID)
	require.Equal(t, "Engineer <script>alert(1)</script>", body.Jobs[0].Title)
	require.Equal(t, "Nairobi", body.Jobs[0].Location)
	require.True(t, body.Jobs[0].Remote)
	require.Equal(t, "Full-time", body.Jobs[0].Type)
	require.Equal(t, "2026-03-02T15:04:05Z", body.Jobs[0].PostedAt)
	require.Equal(t, "https://stawicv.com/jobs/engineer/#apply", body.Jobs[0].URL)
	raw := rec.Body.String()
	require.NotContains(t, raw, "javascript:")
	require.NotContains(t, raw, "how_to_apply")
	require.NotContains(t, raw, "poster")
	require.NotContains(t, raw, "tenant")
}

func TestCompanyJobs_EmptyInvalidErrorAndCancel(t *testing.T) {
	t.Parallel()
	t.Run("empty list is a cacheable 200", func(t *testing.T) {
		t.Parallel()
		mux := embedMux(&embedStub{})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/companies/cmpstawi01/jobs", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Header().Get("Cache-Control"), "s-maxage=")
		require.JSONEq(t, `{"company_id":"cmpstawi01","jobs":[]}`, rec.Body.String())
	})

	t.Run("bad id is a short negative cache and does not query", func(t *testing.T) {
		t.Parallel()
		stub := &embedStub{}
		mux := embedMux(stub)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/companies/not%20an%20id/jobs", nil))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Equal(t, negativeCache, rec.Header().Get("Cache-Control"))
		require.Empty(t, stub.gotID)
		require.Contains(t, rec.Body.String(), "invalid company id")
	})

	t.Run("backend failure is generic and uncached", func(t *testing.T) {
		t.Parallel()
		mux := embedMux(&embedStub{err: errSentinel})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/companies/cmpstawi01/jobs", nil))
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Equal(t, cacheControlNoStore, rec.Header().Get("Cache-Control"))
		require.NotContains(t, rec.Body.String(), "sentinel")
		require.Contains(t, rec.Body.String(), "company jobs failed")
	})

	t.Run("a cancelled request is not cached as an empty list", func(t *testing.T) {
		t.Parallel()
		mux := embedMux(&embedStub{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/companies/cmpstawi01/jobs", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		require.Equal(t, cacheControlNoStore, rec.Header().Get("Cache-Control"))
		require.Empty(t, rec.Body.String())
	})
}

// errSentinel is a backend failure whose text must not reach the client.
var errSentinel = sentinelError("sentinel: secret sql")

type sentinelError string

func (e sentinelError) Error() string { return string(e) }

func TestEmbedFrame_AncestorsEmptyErrorAndEscape(t *testing.T) {
	t.Parallel()
	stub := &embedStub{page: companyJobPage{
		Company: "Stawi <labs>",
		Jobs: []storedCompanyJob{{
			ID: "j1", Title: `Role <script>alert(1)</script>`,
			Location: "Kampala", EmploymentType: "part_time",
			PostedAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
			ApplyURL: "https://stawicv.com/jobs/role/#apply",
		}},
	}}
	mux := embedMux(stub)

	t.Run("live list is frameable and escaped", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/embed/companies/cmpstawi01?accent=%230f8534", nil)
		req.Header.Set("Origin", "https://evil.example")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
		require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
		require.Contains(t, rec.Header().Get("Content-Security-Policy"), "frame-ancestors *")
		require.Contains(t, rec.Header().Get("Content-Security-Policy"), "script-src 'none'")
		require.NotContains(t, rec.Header().Get("X-Frame-Options"), "DENY")
		require.Contains(t, rec.Header().Get("Cache-Control"), "s-maxage=")
		body := rec.Body.String()
		require.Contains(t, body, "Open roles at Stawi &lt;labs&gt;")
		require.NotContains(t, body, "Stawi <labs>")
		require.Contains(t, body, "Role &lt;script&gt;alert(1)&lt;/script&gt;")
		require.NotContains(t, body, "<script>alert")
		require.Contains(t, body, `href="https://stawicv.com/jobs/role/#apply"`)
		require.Contains(t, body, `target="_top"`)
		require.Contains(t, body, "Kampala · Part-time · 2 Jan 2026")
		require.Contains(t, body, "--stawi-accent:#0f8534")
		require.NotContains(t, body, "verified-employer-badge", "an unverified page carries no verified badge")
		require.NotContains(t, body, "evil.example")
	})

	t.Run("verified employer shows the badge", func(t *testing.T) {
		vstub := &embedStub{page: companyJobPage{
			Company: "Verified Co", Verified: true,
			Jobs: []storedCompanyJob{{ID: "j1", Title: "Role", ApplyURL: "https://stawicv.com/jobs/role/#apply"}},
		}}
		rec := httptest.NewRecorder()
		embedMux(vstub).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/companies/cmpstawi01", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `data-testid="verified-employer-badge"`)
		require.Contains(t, rec.Body.String(), "Verified employer")
	})

	t.Run("unsafe accent is replaced", func(t *testing.T) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/companies/cmpstawi01?accent=red;background:url(https://evil.test)", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "--stawi-accent:#0f8534")
		require.NotContains(t, rec.Body.String(), "evil.test")
		require.NotContains(t, rec.Body.String(), "background:url")
	})

	t.Run("empty state", func(t *testing.T) {
		rec := httptest.NewRecorder()
		embedMux(&embedStub{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/companies/cmpstawi01", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), embedEmptyCopy)
		require.NotContains(t, rec.Body.String(), "<ul>")
	})

	t.Run("invalid id", func(t *testing.T) {
		rec := httptest.NewRecorder()
		embedMux(&embedStub{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/companies/-nope", nil))
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), embedInvalidCopy)
		require.Contains(t, rec.Header().Get("Content-Security-Policy"), "frame-ancestors *")
	})

	t.Run("backend failure stays on the page", func(t *testing.T) {
		rec := httptest.NewRecorder()
		embedMux(&embedStub{err: errSentinel}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/embed/companies/cmpstawi01", nil))
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.Equal(t, cacheControlNoStore, rec.Header().Get("Cache-Control"))
		require.Contains(t, rec.Body.String(), embedErrorCopy)
		require.NotContains(t, rec.Body.String(), "sentinel")
	})
}

func TestEmbedScript_CacheableCrossOriginAndSafe(t *testing.T) {
	t.Parallel()
	mux := embedMux(&embedStub{})
	req := httptest.NewRequest(http.MethodGet, "/embed/jobs.js", nil)
	req.Header.Set("Origin", "https://stawi.org")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/javascript")
	require.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	require.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))
	require.Empty(t, rec.Header().Get("Content-Security-Policy"))
	require.Contains(t, rec.Header().Get("Cache-Control"), "public")
	body := rec.Body.String()
	require.NotContains(t, body, "__STAWI_EMBED_CSS__")
	require.Contains(t, body, "[data-stawi-embed]")
	require.Contains(t, body, embedEmptyCopy)
	require.Contains(t, body, embedErrorCopy)
	require.Contains(t, body, embedInvalidCopy)
	require.Contains(t, body, "/api/companies/")
	require.Contains(t, body, `credentials: "omit"`)
	require.Contains(t, body, "textContent")
	require.NotContains(t, body, "innerHTML")
	require.NotContains(t, body, "insertAdjacentHTML")
	require.NotContains(t, body, "document.write")
}

func TestEmbedPreflightAndUnrelatedRoutes(t *testing.T) {
	t.Parallel()
	mux := embedMux(&embedStub{})

	pre := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodOptions, "/api/companies/cmpstawi01/jobs", nil)
	req.Header.Set("Origin", "https://careers.example")
	req.Header.Set("Access-Control-Request-Method", "GET")
	mux.ServeHTTP(pre, req)
	require.Equal(t, http.StatusNoContent, pre.Code)
	require.Equal(t, "*", pre.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(t, pre.Header().Get("Access-Control-Allow-Methods"), "GET")
	require.Empty(t, pre.Header().Get("Access-Control-Allow-Credentials"))
	require.Contains(t, pre.Header().Get("Cache-Control"), "public")

	other := httptest.NewRecorder()
	mux.ServeHTTP(other, httptest.NewRequest(http.MethodGet, "/api/search?q=nurse", nil))
	require.Equal(t, http.StatusNotFound, other.Code)
	require.Empty(t, other.Header().Get("Access-Control-Allow-Origin"))
	require.NotContains(t, other.Header().Get("Content-Security-Policy"), "frame-ancestors")
}
