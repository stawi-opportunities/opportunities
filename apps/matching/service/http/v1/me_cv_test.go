package v1

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

func TestMeCVHandlerRejectsMissingFilePart(t *testing.T) {
	handler := httpmw.NewCandidateAuth(nil)(MeCVHandler(UploadDeps{CV: &cvupload.Service{
		Archive: archive.NewFakeArchive(),
		Text:    &fakeTextExtractor{out: "x"},
	}}))

	// Multipart body with the wrong field name → 400.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("cv", "resume.pdf")
	_, _ = fw.Write([]byte("content"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPut, "/me/cv", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Candidate-ID", "cand_x")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
}
