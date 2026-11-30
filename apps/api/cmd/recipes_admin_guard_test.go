package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Admin tests that fetch the live site refuse a paused or stopped source
// unless forced, so a test does not undo a pause.
func TestLoadFetchableSourceRefusesPausedUnlessForced(t *testing.T) {
	cases := []struct {
		status domain.SourceStatus
		force  bool
		want   int // 0 = loaded
	}{
		{domain.SourceActive, false, 0},
		{domain.SourceDegraded, false, 0},
		{domain.SourcePending, false, 0},
		{domain.SourcePaused, false, http.StatusConflict},
		{domain.SourceDisabled, false, http.StatusConflict},
		{domain.SourcePaused, true, 0},
	}
	for _, tc := range cases {
		t.Run(string(tc.status), func(t *testing.T) {
			repo := newFakeSourceRepo()
			repo.rows["s1"] = &domain.Source{BaseModel: domain.BaseModel{ID: "s1"}, Status: tc.status}
			a := &recipesAdmin{sources: repo}
			target := "/admin/sources/s1/test"
			if tc.force {
				target += "?force=true"
			}
			req := httptest.NewRequest(http.MethodPost, target, nil)
			req.SetPathValue("id", "s1")
			rec := httptest.NewRecorder()
			src := a.loadFetchableSource(rec, req)
			if tc.want == 0 {
				if src == nil {
					t.Fatalf("source refused: %d %s", rec.Code, rec.Body.String())
				}
				return
			}
			if src != nil || rec.Code != tc.want {
				t.Fatalf("got src=%v code=%d, want refusal %d", src != nil, rec.Code, tc.want)
			}
		})
	}
}
