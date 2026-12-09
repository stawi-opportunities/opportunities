package v1

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/archive"
)

// fakeTextExtractor returns a hard-coded plain-text extraction.
type fakeTextExtractor struct{ out string }

func (f *fakeTextExtractor) FromPDF(context.Context, []byte) (string, error)  { return f.out, nil }
func (f *fakeTextExtractor) FromDOCX(context.Context, []byte) (string, error) { return f.out, nil }
func (f *fakeTextExtractor) FromDOC(context.Context, []byte) (string, error)  { return f.out, nil }

func TestUploadHandlerRejectsMissingCandidateID(t *testing.T) {
	handler := UploadHandler(UploadDeps{CV: &cvupload.Service{
		Archive: archive.NewFakeArchive(),
		Text:    &fakeTextExtractor{out: "x"},
	}})

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("cv", "resume.pdf")
	_, _ = fw.Write([]byte("content"))
	_ = mw.Close()

	req := httptest.NewRequest(http.MethodPost, "/candidates/cv/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400", rec.Code)
	}
}
