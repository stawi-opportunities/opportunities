package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHowToApplyBackfillHandler_ReportsWhyTheProductDBIsUnavailable(t *testing.T) {
	h := HowToApplyBackfillHandler(HowToApplyBackfillDeps{
		Unavailable: "the crawl database has no opportunities table; set PRODUCT_DATABASE_URL to the matching database",
	})
	rec := httptest.NewRecorder()

	h(rec, httptest.NewRequest(http.MethodPost, "/admin/how-to-apply/backfill", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "PRODUCT_DATABASE_URL") {
		t.Fatalf("body %q must name the missing setting", rec.Body.String())
	}
}

// The handler runs on many requests at once; it must not write the captured
// reason (a data race under -race) and must keep reporting the default.
func TestHowToApplyBacklogHandler_ConcurrentRequestsDoNotRace(t *testing.T) {
	h := HowToApplyBacklogHandler(nil, "")
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h(rec, httptest.NewRequest(http.MethodGet, "/admin/how-to-apply/backlog", nil))
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "database not configured") {
				t.Errorf("status=%d body=%q", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
}
