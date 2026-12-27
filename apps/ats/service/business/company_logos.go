package business

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"buf.build/gen/go/antinvestor/files/connectrpc/go/v2/files/v1/filesv1connect"
	filesv1 "buf.build/gen/go/antinvestor/files/protocolbuffers/go/files/v1"
	"github.com/pitabwire/util"
	"golang.org/x/image/webp"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// CompanyLogoMaxBytes is the largest accepted company logo file (512 KiB).
const CompanyLogoMaxBytes = 512 << 10

const (
	companyLogoMinSide   = 16
	companyLogoMaxSide   = 4096
	companyLogoMaxPixels = 4_000_000
	companyLogoFetchTime = 15 * time.Second
)

// CompanyLogos stores company logo images in the platform files service as
// PUBLIC media and fetches remote logo URLs safely before storing them.
type CompanyLogos interface {
	// Store saves data as public media and returns its durable public URL.
	Store(ctx context.Context, filename, contentType string, data []byte) (publicURL string, err error)
	// Fetch downloads a remote logo URL within CompanyLogoMaxBytes.
	Fetch(ctx context.Context, rawURL string) (data []byte, contentType string, err error)
	// StoredURL reports whether rawURL is already one of our stored public
	// media URLs (so an update does not download and upload it again).
	StoredURL(rawURL string) bool
}

// FilesCompanyLogos is CompanyLogos backed by service-files (PUBLIC media)
// and an SSRF-safe HTTP client for remote logo URLs.
type FilesCompanyLogos struct {
	Client        filesv1connect.FilesServiceClient
	PublicBaseURL string
	// HTTP is optional; NewCompanyLogoHTTPClient supplies the safe default.
	HTTP *http.Client
}

// Store uploads data via FilesService.UploadContent with PUBLIC visibility.
func (f FilesCompanyLogos) Store(
	ctx context.Context, filename, contentType string, data []byte,
) (string, error) {
	if f.Client == nil {
		return "", fmt.Errorf("%w: files service not configured", models.ErrUnavailable)
	}
	if len(data) == 0 {
		return "", fmt.Errorf("%w: logo file is empty", models.ErrInvalid)
	}
	base := strings.TrimRight(strings.TrimSpace(f.PublicBaseURL), "/")
	if base == "" {
		return "", fmt.Errorf("%w: files public URL base not configured", models.ErrUnavailable)
	}
	if strings.TrimSpace(filename) == "" {
		filename = "company-logo." + logoExt(contentType)
	}
	hash := sha256.Sum256(data)
	idem := "company-logo-" + hex.EncodeToString(hash[:16])
	stream, err := f.Client.UploadContent(atHomePartition(ctx))
	if err != nil {
		return "", fmt.Errorf("%w: files upload open: %w", models.ErrUnavailable, err)
	}
	if err := stream.Send(&filesv1.UploadContentRequest{
		Data: &filesv1.UploadContentRequest_Metadata{
			Metadata: &filesv1.UploadMetadata{
				ContentType: contentType,
				Filename:    filename,
				TotalSize:   int64(len(data)),
				Visibility:  filesv1.MediaMetadata_VISIBILITY_PUBLIC,
			},
		},
		IdempotencyKey: idem,
	}); err != nil {
		return "", fmt.Errorf("%w: files upload metadata: %w", models.ErrUnavailable, err)
	}
	if err := stream.Send(&filesv1.UploadContentRequest{
		Data:           &filesv1.UploadContentRequest_Chunk{Chunk: data},
		IdempotencyKey: idem,
	}); err != nil {
		return "", fmt.Errorf("%w: files upload chunk: %w", models.ErrUnavailable, err)
	}
	resp, err := stream.CloseAndReceive()
	if err != nil {
		return "", fmt.Errorf("%w: files upload finish: %w", models.ErrUnavailable, err)
	}
	serverName, mediaID := resp.GetServerName(), resp.GetMediaId()
	if (serverName == "" || mediaID == "") && strings.HasPrefix(resp.GetContentUri(), "mxc://") {
		rest := strings.TrimPrefix(resp.GetContentUri(), "mxc://")
		serverName, mediaID, _ = strings.Cut(rest, "/")
	}
	if serverName == "" || mediaID == "" {
		return "", fmt.Errorf("%w: files upload returned no media id", models.ErrUnavailable)
	}
	return base + "/" + url.PathEscape(serverName) + "/" + url.PathEscape(mediaID), nil
}

// Fetch downloads a remote logo URL with the safe client, refusing private
// addresses and oversized responses.
func (f FilesCompanyLogos) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := validateLogoFetchURL(rawURL)
	if err != nil {
		return nil, "", err
	}
	client := f.HTTP
	if client == nil {
		client = NewCompanyLogoHTTPClient()
	}
	fetchCtx, cancel := context.WithTimeout(ctx, companyLogoFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", fmt.Errorf("logo fetch request: %w", err)
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,*/*;q=0.1")
	req.Header.Set("User-Agent", "stawi-cv-company-logo/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("logo fetch: %w", err)
	}
	defer util.CloseAndLogOnError(ctx, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("logo fetch: upstream status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, CompanyLogoMaxBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("logo fetch read: %w", err)
	}
	if len(data) > CompanyLogoMaxBytes {
		return nil, "", fmt.Errorf("%w: logo must be 512 KB or smaller", models.ErrInvalid)
	}
	if len(data) == 0 {
		return nil, "", fmt.Errorf("%w: logo image is empty", models.ErrInvalid)
	}
	return data, resp.Header.Get("Content-Type"), nil
}

// StoredURL reports whether rawURL points at our public files media path.
func (f FilesCompanyLogos) StoredURL(rawURL string) bool {
	base := strings.TrimRight(strings.TrimSpace(f.PublicBaseURL), "/")
	if base == "" {
		return false
	}
	return strings.HasPrefix(strings.TrimSpace(rawURL), base+"/")
}

func validateLogoFetchURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("%w: logo URL is empty", models.ErrInvalid)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil, fmt.Errorf("%w: logo must be an http(s) image URL", models.ErrInvalid)
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return nil, fmt.Errorf("%w: logo URL must use port 80 or 443", models.ErrInvalid)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") {
		return nil, fmt.Errorf("%w: logo URL is not a public address", models.ErrInvalid)
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicIP(ip) {
		return nil, fmt.Errorf("%w: logo URL is not a public address", models.ErrInvalid)
	}
	return u, nil
}

// NewCompanyLogoHTTPClient returns an HTTP client that refuses connections
// to private, loopback, link-local or carrier-grade NAT addresses (SSRF) and
// re-validates each redirect.
func NewCompanyLogoHTTPClient() *http.Client {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(_, address string, _ syscall.RawConn) error {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			if port != "80" && port != "443" {
				return errors.New("logo fetch: port not allowed")
			}
			ip := net.ParseIP(strings.Trim(host, "[]"))
			if ip == nil || !isPublicIP(ip) {
				return errors.New("logo fetch: address is not public")
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return &http.Client{
		Timeout:   companyLogoFetchTime,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("logo fetch: too many redirects")
			}
			_, err := validateLogoFetchURL(req.URL.String())
			return err
		},
	}
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		// 100.64.0.0/10 carrier-grade NAT.
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return false
		}
	}
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	return true
}

// validateCompanyLogo checks the bytes are a real PNG, JPEG or WebP image
// within the size and pixel limits, and returns the sniffed MIME type (the
// client-supplied type and filename are ignored).
func validateCompanyLogo(data []byte, _ string) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("%w: logo file is empty", models.ErrInvalid)
	}
	if len(data) > CompanyLogoMaxBytes {
		return "", fmt.Errorf("%w: logo must be 512 KB or smaller", models.ErrInvalid)
	}
	ct := sniffCompanyLogoType(data)
	if ct == "" {
		return "", fmt.Errorf("%w: logo must be a PNG, JPEG or WebP image", models.ErrInvalid)
	}
	var (
		cfg image.Config
		err error
	)
	switch ct {
	case "image/jpeg":
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	case "image/png":
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	case "image/webp":
		cfg, err = webp.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil {
		return "", fmt.Errorf("%w: the logo image could not be read", models.ErrInvalid)
	}
	if cfg.Width < companyLogoMinSide || cfg.Height < companyLogoMinSide {
		return "", fmt.Errorf("%w: logo must be at least %d×%d pixels", models.ErrInvalid,
			companyLogoMinSide, companyLogoMinSide)
	}
	if cfg.Width > companyLogoMaxSide || cfg.Height > companyLogoMaxSide ||
		int64(cfg.Width)*int64(cfg.Height) > companyLogoMaxPixels {
		return "", fmt.Errorf("%w: logo dimensions are too large (max 4096×4096, 4 MP)", models.ErrInvalid)
	}
	return ct, nil
}

func sniffCompanyLogoType(data []byte) string {
	switch ct := http.DetectContentType(data); ct {
	case "image/jpeg", "image/png", "image/webp":
		return ct
	default:
		return ""
	}
}

func logoExt(contentType string) string {
	switch contentType {
	case "image/jpeg":
		return "jpg"
	case "image/webp":
		return "webp"
	default:
		return "png"
	}
}

func companyLogoFilename(contentType string) string {
	return "company-logo." + logoExt(contentType)
}
