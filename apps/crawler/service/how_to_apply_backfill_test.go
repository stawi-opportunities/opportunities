package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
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
