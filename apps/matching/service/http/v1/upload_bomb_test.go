package v1

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

// realTextExtractor is the production adapter shape (cmd/main.go).
type realTextExtractor struct{}

func (realTextExtractor) FromPDF(b []byte) (string, error)  { return extraction.ExtractTextFromPDF(b) }
func (realTextExtractor) FromDOCX(b []byte) (string, error) { return extraction.ExtractTextFromDOCX(b) }

type countingStructure struct{ calls atomic.Int32 }

func (c *countingStructure) ExtractCV(context.Context, string) (*extraction.CVFields, error) {
	c.calls.Add(1)
	return &extraction.CVFields{Name: "x"}, nil
}

// docxBomb is a small DOCX whose word/document.xml decompresses to size
// bytes, streamed so the test never holds the expansion.
func docxBomb(t *testing.T, size int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "word/document.xml", Method: zip.Deflate})
	require.NoError(t, err)
	_, err = w.Write([]byte(`<w:document><w:body><w:p><w:r><w:t>`))
	require.NoError(t, err)
	chunk := bytes.Repeat([]byte{'A'}, 1<<20)
	for n := 0; n < size; n += len(chunk) {
		_, err = w.Write(chunk)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

func TestUploadHandler_RejectsDOCXBombWith413(t *testing.T) {
	structure := &countingStructure{}
	handler := UploadHandler(UploadDeps{
		Archive:   archive.NewFakeArchive(),
		Text:      realTextExtractor{},
		Structure: structure,
	})
	bomb := docxBomb(t, 256<<20)

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	require.NoError(t, mw.WriteField("candidate_id", "cand-bomb"))
	fw, err := mw.CreateFormFile("cv", "resume.docx")
	require.NoError(t, err)
	_, err = fw.Write(bomb)
	require.NoError(t, err)
	require.NoError(t, mw.Close())
	req := httptest.NewRequest(http.MethodPost, "/candidates/cv/upload", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()

	handler(rec, req)

	require.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
	var got map[string]string
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "document_too_large", got["code"])
	require.Zero(t, structure.calls.Load(), "a rejected document must never reach the LLM")
}
