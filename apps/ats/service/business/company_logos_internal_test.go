package business

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func testLogoPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.SetRGBA(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestValidateCompanyLogo(t *testing.T) {
	good := testLogoPNG(t, 64, 64)
	ct, err := validateCompanyLogo(good, "text/plain")
	require.NoError(t, err)
	require.Equal(t, "image/png", ct, "sniffs bytes, ignores client content type")

	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"empty":        {data: nil, want: "empty"},
		"unsupported":  {data: []byte("<svg></svg>"), want: "PNG, JPEG or WebP"},
		"too small":    {data: testLogoPNG(t, 8, 8), want: "at least 16"},
		"dimensions":   {data: testLogoPNG(t, 5000, 20), want: "too large"},
		"too big file": {data: bytes.Repeat([]byte("x"), CompanyLogoMaxBytes+1), want: "512 KB"},
	} {
		t.Run(name, func(t *testing.T) {
			_, vErr := validateCompanyLogo(tc.data, "")
			require.Error(t, vErr)
			require.Contains(t, vErr.Error(), tc.want)
		})
	}
}

func TestValidateLogoFetchURLRejectsPrivateTargets(t *testing.T) {
	for _, raw := range []string{
		"http://localhost/logo.png",
		"http://127.0.0.1/logo.png",
		"http://10.0.0.5/logo.png",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]/logo.png",
		"http://100.64.0.1/logo.png",
		"http://user:pass@example.com/logo.png",
		"http://example.com:8080/logo.png",
		"ftp://example.com/logo.png",
	} {
		if _, err := validateLogoFetchURL(raw); err == nil {
			t.Errorf("validateLogoFetchURL(%q) accepted a private/invalid target", raw)
		}
	}
	if _, err := validateLogoFetchURL("https://example.com/brand/logo.png"); err != nil {
		t.Errorf("public https logo URL refused: %v", err)
	}
}

// The safe client refuses a loopback target even when the caller bypasses
// validateLogoFetchURL (a redirect or DNS result to a private IP).
func TestCompanyLogoHTTPClientBlocksLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(testLogoPNG(t, 32, 32))
	}))
	defer srv.Close()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	_, err = NewCompanyLogoHTTPClient().Do(req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "logo fetch")
}
