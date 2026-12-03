//go:build integration

package v1

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const portfolioBucket = "portfolio-test"

// PortfolioSuite runs the portfolio routes against real PostgreSQL and a
// real S3-compatible store (MinIO), the way they run in production.
type PortfolioSuite struct {
	suite.Suite
	ctx     context.Context
	gdb     *gorm.DB // owner (superuser): fixtures and checks, bypasses RLS
	app     *gorm.DB // app role, subject to row-level security
	objects *archive.S3Objects
	svc     *portfolio.Service
	srv     *httptest.Server
	now     time.Time
	mu      sync.Mutex
}

func TestPortfolioSuite(t *testing.T) { suite.Run(t, new(PortfolioSuite)) }

func (s *PortfolioSuite) SetupSuite() {
	t := s.T()
	s.ctx = context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, s.ctx)
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: owner}), &gorm.Config{})
	s.Require().NoError(err)
	s.gdb = gdb
	s.app, err = gorm.Open(postgres.New(postgres.Config{Conn: app}), &gorm.Config{})
	s.Require().NoError(err)

	endpoint, ak, sk := testhelpers.MinIOContainer(t, s.ctx)
	if !strings.HasPrefix(endpoint, "http") {
		endpoint = "http://" + endpoint
	}
	raw := s3.New(s3.Options{Region: "auto", BaseEndpoint: aws.String(endpoint), UsePathStyle: true,
		Credentials: awscreds.NewStaticCredentialsProvider(ak, sk, "")})
	_, err = raw.CreateBucket(s.ctx, &s3.CreateBucketInput{Bucket: aws.String(portfolioBucket)})
	s.Require().NoError(err)
	s.objects = archive.NewS3Objects(archive.S3ObjectsConfig{AccessKeyID: ak, SecretAccessKey: sk,
		Bucket: portfolioBucket, Endpoint: endpoint, PathStyle: true})

	s.now = time.Now().UTC()
	s.srv = httptest.NewServer(http.NotFoundHandler()) // replaced in SetupTest
}

func (s *PortfolioSuite) clock() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

func (s *PortfolioSuite) advance(d time.Duration) {
	s.mu.Lock()
	s.now = s.now.Add(d)
	s.mu.Unlock()
}

func (s *PortfolioSuite) SetupTest() {
	s.Require().NoError(s.gdb.Exec(`TRUNCATE candidate_portfolio_items`).Error)
	s.srv.Close()
	mux := http.NewServeMux()
	// The server URL is only known after start; the signer needs it.
	s.srv = httptest.NewUnstartedServer(mux)
	s.srv.Start()
	signer, err := portfolio.NewSigner(testSigningKey, s.srv.URL, 15*time.Minute, s.clock)
	s.Require().NoError(err)
	lim := portfolio.DefaultLimits
	lim.MaxPhotos = 3
	lim.UploadsPerHour = 5
	s.svc = portfolio.NewService(portfolio.NewGormRepository(func(ctx context.Context, _ bool) *gorm.DB {
		return s.app.WithContext(ctx)
	}), s.objects, signer, lim)
	s.svc.Now = s.clock
	// Internal and admin routes use the production middleware with no
	// authenticator: every call without a verified token is refused.
	PortfolioRoutes{
		Seeker: httpmw.NewCandidateAuthAllowHeader(),
		Internal: func(h http.Handler) http.Handler {
			return httpmw.RequireServiceCaller(nil, []string{"service_ats"}, "matching", h)
		},
		Admin: func(h http.Handler) http.Handler {
			return httpmw.RequireAdmin(httpmw.AdminAuthConfig{SharedSecret: "admin-secret-0123456789abcdef"}, h)
		},
	}.Register(mux, s.svc)
}

func (s *PortfolioSuite) TearDownSuite() { s.srv.Close() }

// --- helpers ---

func (s *PortfolioSuite) do(method, path, profile string, body io.Reader, contentType string) *http.Response {
	req, err := http.NewRequestWithContext(s.ctx, method, s.srv.URL+path, body)
	s.Require().NoError(err)
	if profile != "" {
		req.Header.Set("X-Profile-ID", profile)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func (s *PortfolioSuite) upload(profile string, photo []byte) *http.Response {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "IMG_2041.jpg")
	s.Require().NoError(err)
	_, _ = fw.Write(photo)
	s.Require().NoError(mw.Close())
	return s.do(http.MethodPut, "/me/portfolio/photos", profile, &buf, mw.FormDataContentType())
}

func (s *PortfolioSuite) uploadOK(profile string) portfolio.PhotoView {
	resp := s.upload(profile, phonePhoto(s.T()))
	body := readAll(resp)
	s.Require().Equal(http.StatusCreated, resp.StatusCode, body)
	var out struct{ Photo portfolio.PhotoView }
	s.Require().NoError(json.Unmarshal([]byte(body), &out))
	return out.Photo
}

func (s *PortfolioSuite) view(profile string) portfolio.View {
	resp := s.do(http.MethodGet, "/me/portfolio", profile, nil, "")
	s.Require().Equal(http.StatusOK, resp.StatusCode)
	var v portfolio.View
	s.Require().NoError(json.NewDecoder(resp.Body).Decode(&v))
	return v
}

func (s *PortfolioSuite) fetch(rawURL string) *http.Response {
	resp, err := http.Get(rawURL) //nolint:noctx // test
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readAll(resp *http.Response) string {
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

const testSigningKey = "portfolio-test-signing-key-0123456789abcdef"

const testGPSMarker = "GPS-0.0917S-34.7680E-KISUMU"

// phonePhoto is a JPEG carrying an EXIF segment with GPS data, as a phone
// camera writes it.
func phonePhoto(t *testing.T) []byte {
	t.Helper()
	return phonePhotoN(t, 120)
}

// phonePhotoN is phonePhoto with blue level n: a different photo.
func phonePhotoN(t *testing.T, n uint8) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	for y := 0; y < 240; y++ {
		for x := 0; x < 320; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), n, 255})
		}
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}))
	jpg := buf.Bytes()

	bo := binary.LittleEndian
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, bo, uint16(42))
	_ = binary.Write(&tiff, bo, uint32(8))
	_ = binary.Write(&tiff, bo, uint16(1))
	_ = binary.Write(&tiff, bo, uint16(0x8825)) // GPS IFD pointer
	_ = binary.Write(&tiff, bo, uint16(4))
	_ = binary.Write(&tiff, bo, uint32(1))
	_ = binary.Write(&tiff, bo, uint32(26))
	_ = binary.Write(&tiff, bo, uint32(0))
	_ = binary.Write(&tiff, bo, uint16(1))
	_ = binary.Write(&tiff, bo, uint16(0x0002))
	_ = binary.Write(&tiff, bo, uint16(2))
	_ = binary.Write(&tiff, bo, uint32(len(testGPSMarker)+1))
	_ = binary.Write(&tiff, bo, uint32(44))
	_ = binary.Write(&tiff, bo, uint32(0))
	tiff.WriteString(testGPSMarker)
	tiff.WriteByte(0)
	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	out = append(out, payload...)
	out = append(out, jpg[2:]...)
	require.True(t, bytes.Contains(out, []byte(testGPSMarker)))
	return out
}

// --- tests ---

func (s *PortfolioSuite) TestUpload_StoresPrivatelyWithoutMetadataAndServesSignedURL() {
	photo := s.uploadOK("prof_cook")
	s.NotEmpty(photo.URL)
	s.NotEmpty(photo.ThumbURL)

	// Stored objects: re-encoded JPEG, no EXIF, no GPS, no profile id in the key.
	full, thumb := portfolio.ObjectKeys("prof_cook", photo.ID)
	s.NotContains(full, "prof_cook")
	for _, key := range []string{full, thumb} {
		b, err := s.objects.GetObject(s.ctx, key)
		s.Require().NoError(err, key)
		s.False(bytes.Contains(b, []byte(testGPSMarker)), "GPS data stored in %s", key)
		s.False(bytes.Contains(b, []byte("Exif\x00\x00")), "EXIF stored in %s", key)
	}

	// The signed URL serves the clean bytes with private, no-sniff headers.
	resp := s.fetch(photo.URL)
	s.Require().Equal(http.StatusOK, resp.StatusCode)
	s.Equal("image/jpeg", resp.Header.Get("Content-Type"))
	s.Equal("nosniff", resp.Header.Get("X-Content-Type-Options"))
	s.Contains(resp.Header.Get("Cache-Control"), "private")
	s.Contains(resp.Header.Get("X-Robots-Tag"), "noindex")
	served, _ := io.ReadAll(resp.Body)
	s.False(bytes.Contains(served, []byte(testGPSMarker)))
	_, err := jpeg.Decode(bytes.NewReader(served))
	s.NoError(err)
}

func (s *PortfolioSuite) TestPhotoURL_RefusesAnonymousTamperedExpiredAndRemoved() {
	photo := s.uploadOK("prof_mason")
	u, err := url.Parse(photo.URL)
	s.Require().NoError(err)

	bare := s.srv.URL + u.Path
	s.Equal(http.StatusNotFound, s.fetch(bare).StatusCode, "no signature: anonymous cannot fetch")

	q := u.Query()
	q.Set("sig", strings.Repeat("a", 64))
	s.Equal(http.StatusNotFound, s.fetch(bare+"?"+q.Encode()).StatusCode, "forged signature")

	other := strings.Replace(photo.URL, "/full?", "/thumb?", 1)
	s.Equal(http.StatusNotFound, s.fetch(other).StatusCode, "signature of one variant does not open another")

	s.advance(20 * time.Minute)
	s.Equal(http.StatusNotFound, s.fetch(photo.URL).StatusCode, "expired URL")
	s.advance(-20 * time.Minute)

	s.Equal(http.StatusOK, s.fetch(photo.URL).StatusCode)
	resp := s.do(http.MethodDelete, "/me/portfolio/photos/"+photo.ID, "prof_mason", nil, "")
	s.Equal(http.StatusNoContent, resp.StatusCode)
	s.Equal(http.StatusNotFound, s.fetch(photo.URL).StatusCode, "removed photo is not served even with a valid signature")
	full, _ := portfolio.ObjectKeys("prof_mason", photo.ID)
	_, err = s.objects.GetObject(s.ctx, full)
	s.ErrorIs(err, archive.ErrNotFound, "objects are deleted with the photo")
}

func (s *PortfolioSuite) TestDelete_OnlyTheOwner() {
	photo := s.uploadOK("prof_owner")
	resp := s.do(http.MethodDelete, "/me/portfolio/photos/"+photo.ID, "prof_intruder", nil, "")
	s.Equal(http.StatusNotFound, resp.StatusCode)
	s.Len(s.view("prof_owner").Photos, 1)
	s.Empty(s.view("prof_intruder").Photos, "another seeker sees none of it")
}

func (s *PortfolioSuite) TestUpload_Limits() {
	for i := 0; i < 3; i++ {
		s.uploadOK("prof_salon")
	}
	resp := s.upload("prof_salon", phonePhoto(s.T()))
	s.Equal(http.StatusUnprocessableEntity, resp.StatusCode)
	s.Contains(readAll(resp), "photo_limit")

	// Delete-and-reupload still counts toward the hourly limit (5).
	v := s.view("prof_salon")
	for _, p := range v.Photos {
		s.Equal(http.StatusNoContent, s.do(http.MethodDelete, "/me/portfolio/photos/"+p.ID, "prof_salon", nil, "").StatusCode)
	}
	s.uploadOK("prof_salon")
	s.uploadOK("prof_salon")
	resp = s.upload("prof_salon", phonePhoto(s.T()))
	s.Equal(http.StatusTooManyRequests, resp.StatusCode)

	resp = s.upload("prof_other", []byte("%PDF-1.4 not a photo"))
	s.Equal(http.StatusUnsupportedMediaType, resp.StatusCode)
	resp = s.upload("prof_other", make([]byte, portfolio.DefaultLimits.MaxPhotoBytes+10))
	s.Equal(http.StatusRequestEntityTooLarge, resp.StatusCode)
	resp = s.do(http.MethodPut, "/me/portfolio/photos", "", strings.NewReader("x"), "multipart/form-data; boundary=x")
	s.Equal(http.StatusUnauthorized, resp.StatusCode)
}

func (s *PortfolioSuite) TestUpload_ConcurrentUploadsCannotExceedThePhotoLimit() {
	var wg sync.WaitGroup
	codes := make(chan int, 6)
	photo := phonePhoto(s.T())
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var buf bytes.Buffer
			mw := multipart.NewWriter(&buf)
			fw, _ := mw.CreateFormFile("file", "a.jpg")
			_, _ = fw.Write(photo)
			_ = mw.Close()
			req, _ := http.NewRequest(http.MethodPut, s.srv.URL+"/me/portfolio/photos", &buf)
			req.Header.Set("X-Profile-ID", "prof_race")
			req.Header.Set("Content-Type", mw.FormDataContentType())
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				codes <- resp.StatusCode
				_ = resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	close(codes)
	created := 0
	for c := range codes {
		if c == http.StatusCreated {
			created++
		}
	}
	s.Equal(3, created)
	s.Len(s.view("prof_race").Photos, 3)
}

func (s *PortfolioSuite) TestUpdate_TextCaptionsAndOrder() {
	a := s.uploadOK("prof_farm")
	b := s.uploadOK("prof_farm")
	body := `{"photos":[{"id":"` + b.ID + `","caption":" Maize harvest, 2 acres "},{"id":"` + a.ID + `","caption":"Dairy shed"}],
	  "work":[{"title":"Farm hand","where":"Nyeri","when":"2021–2024","description":"Milking 12 cows\nPlanting"}],
	  "links":[{"url":"facebook.com/kamau.farm","label":"Farm page"}]}`
	resp := s.do(http.MethodPut, "/me/portfolio", "prof_farm", strings.NewReader(body), "application/json")
	s.Require().Equal(http.StatusOK, resp.StatusCode, readAll(resp))
	s.Equal("private, no-store", resp.Header.Get("Cache-Control"))

	v := s.view("prof_farm")
	s.Require().Len(v.Photos, 2)
	s.Equal(b.ID, v.Photos[0].ID)
	s.Equal("Maize harvest, 2 acres", v.Photos[0].Caption)
	s.Equal([]portfolio.WorkView{{ID: v.Work[0].ID, Title: "Farm hand", Where: "Nyeri", When: "2021–2024", Description: "Milking 12 cows\nPlanting"}}, v.Work)
	s.Equal("https://facebook.com/kamau.farm", v.Links[0].URL)
	s.NotNil(v.Limits)

	// Replacing text replaces it; photos not listed keep their place.
	resp = s.do(http.MethodPut, "/me/portfolio", "prof_farm", strings.NewReader(`{"work":[],"links":[]}`), "application/json")
	s.Require().Equal(http.StatusOK, resp.StatusCode)
	v = s.view("prof_farm")
	s.Empty(v.Work)
	s.Empty(v.Links)
	s.Len(v.Photos, 2)

	cases := []struct{ body, code string }{
		{`{"links":[{"url":"javascript:alert(1)"}]}`, "invalid_link"},
		{`{"work":[{"where":"no title"}]}`, "invalid_work"},
		{`{"photos":[{"id":"someone-elses","caption":"x"}]}`, "unknown_photo"},
		{`{not json`, "invalid_json"},
	}
	for _, tc := range cases {
		resp := s.do(http.MethodPut, "/me/portfolio", "prof_farm", strings.NewReader(tc.body), "application/json")
		s.Equal(http.StatusBadRequest, resp.StatusCode, tc.body)
		s.Contains(readAll(resp), tc.code)
	}
	// A seeker cannot caption another seeker's photo.
	resp = s.do(http.MethodPut, "/me/portfolio", "prof_thief", strings.NewReader(`{"photos":[{"id":"`+a.ID+`","caption":"mine"}]}`), "application/json")
	s.Equal(http.StatusBadRequest, resp.StatusCode)
}

func (s *PortfolioSuite) TestInternalAndAdminRoutes_RefuseUnauthenticatedCallers() {
	s.uploadOK("prof_private")
	s.Equal(http.StatusUnauthorized, s.do(http.MethodGet, "/_internal/portfolio?profile_id=prof_private", "", nil, "").StatusCode)
	s.Equal(http.StatusUnauthorized, s.do(http.MethodGet, "/_internal/portfolio?profile_id=prof_private", "prof_private", nil, "").StatusCode,
		"a seeker token is not a service token")
	s.NotEqual(http.StatusOK, s.do(http.MethodGet, "/_admin/portfolio?profile_id=prof_private", "", nil, "").StatusCode)
}

func (s *PortfolioSuite) TestAdminModeration_RemovesThePhoto() {
	photo := s.uploadOK("prof_flagged")
	req, _ := http.NewRequest(http.MethodDelete, s.srv.URL+"/_admin/portfolio/items/"+photo.ID+"?note=not+their+work", nil)
	req.Header.Set("X-Admin-Token", "admin-secret-0123456789abcdef")
	resp, err := http.DefaultClient.Do(req)
	s.Require().NoError(err)
	_ = resp.Body.Close()
	s.Require().Equal(http.StatusNoContent, resp.StatusCode)

	s.Empty(s.view("prof_flagged").Photos)
	s.Equal(http.StatusNotFound, s.fetch(photo.URL).StatusCode)
	var it portfolio.Item
	s.Require().NoError(s.gdb.Unscoped().Where("id = ?", photo.ID).Take(&it).Error)
	s.NotNil(it.ModeratedAt)
	s.Equal("not their work", it.ModerationNote)
}

func (s *PortfolioSuite) TestStorageDown_TextStillWorks() {
	down := portfolio.NewService(s.svc.Repo, nil, s.svc.Signer, s.svc.Limits)
	_, err := down.UploadPhoto(s.ctx, "prof_x", phonePhoto(s.T()))
	s.ErrorIs(err, portfolio.ErrStorageUnavailable)
	v, err := down.Update(s.ctx, "prof_x", portfolio.UpdateInput{Work: []portfolio.WorkInput{{Title: "House help"}}})
	s.Require().NoError(err)
	s.Len(v.Work, 1)
}

// Row-level security: whatever the application code does, a transaction
// reaches only the bound profile's rows; the service scope reads all and
// writes none; no binding sees nothing.
func (s *PortfolioSuite) TestRLS_IsolatesProfiles() {
	s.uploadOK("prof_alice")
	resp := s.do(http.MethodPut, "/me/portfolio", "prof_bob", strings.NewReader(`{"work":[{"title":"Gardener"}]}`), "application/json")
	s.Require().Equal(http.StatusOK, resp.StatusCode)

	count := func(bind string, args ...any) (n int64) {
		s.Require().NoError(s.app.WithContext(s.ctx).Transaction(func(tx *gorm.DB) error {
			if bind != "" {
				if err := tx.Exec(bind, args...).Error; err != nil {
					return err
				}
			}
			return tx.Model(&portfolio.Item{}).Count(&n).Error
		}))
		return n
	}
	s.Equal(int64(0), count(""), "no binding: no rows")
	s.Equal(int64(1), count(`SELECT set_config('stawi.portfolio_owner', ?, true)`, "prof_bob"), "a query without a profile filter still sees only bob's")
	s.Equal(int64(2), count(`SELECT set_config('stawi.portfolio_scope', 'service', true)`))
	for i := 0; i < 3; i++ {
		s.Equal(int64(0), count(""), "the binding is transaction-local")
	}

	write := func(bind, stmt string, args ...any) (int64, error) {
		var n int64
		err := s.app.WithContext(s.ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(bind).Error; err != nil {
				return err
			}
			res := tx.Exec(stmt, args...)
			n = res.RowsAffected
			return res.Error
		})
		return n, err
	}
	n, err := write(`SELECT set_config('stawi.portfolio_owner', 'prof_bob', true)`,
		`UPDATE candidate_portfolio_items SET caption = 'hacked' WHERE profile_id = 'prof_alice'`)
	s.NoError(err)
	s.Zero(n, "bob cannot change alice's rows")
	_, err = write(`SELECT set_config('stawi.portfolio_owner', 'prof_bob', true)`,
		`INSERT INTO candidate_portfolio_items (id, profile_id, kind) VALUES ('x1', 'prof_alice', 'link')`)
	s.Error(err, "bob cannot insert rows for alice")
	n, err = write(`SELECT set_config('stawi.portfolio_scope', 'service', true)`,
		`DELETE FROM candidate_portfolio_items`)
	s.NoError(err)
	s.Zero(n, "the service scope deletes nothing")
	n, err = write(`SELECT set_config('stawi.portfolio_scope', 'service', true)`,
		`UPDATE candidate_portfolio_items SET caption = 'x'`)
	s.NoError(err)
	s.Zero(n, "the service scope updates nothing")
}

func (s *PortfolioSuite) TestModeratedItemsCannotBeAddedBack() {
	photo := s.uploadOK("prof_spam")
	resp := s.do(http.MethodPut, "/me/portfolio", "prof_spam",
		strings.NewReader(`{"links":[{"url":"https://scam.example/win"}]}`), "application/json")
	s.Require().Equal(http.StatusOK, resp.StatusCode)
	link := s.view("prof_spam").Links[0]

	for _, id := range []string{photo.ID, link.ID} {
		s.Require().NoError(s.svc.Moderate(s.ctx, id, "spam"))
	}
	s.Empty(s.view("prof_spam").Links)

	resp = s.upload("prof_spam", phonePhoto(s.T()))
	s.Equal(http.StatusUnprocessableEntity, resp.StatusCode)
	s.Contains(readAll(resp), "removed_by_moderation")
	resp = s.do(http.MethodPut, "/me/portfolio", "prof_spam",
		strings.NewReader(`{"links":[{"url":"scam.example/win"}]}`), "application/json")
	s.Equal(http.StatusUnprocessableEntity, resp.StatusCode)
	s.Contains(readAll(resp), "removed_by_moderation")
}

// Without a dedicated signing key the feature is off: the seeker's GET is a
// 404 (the UI hides the tab), every other route 503.
func (s *PortfolioSuite) TestNoSigningKey_FeatureOff() {
	mux := http.NewServeMux()
	off := portfolio.NewService(s.svc.Repo, s.objects, nil, s.svc.Limits)
	PortfolioRoutes{
		Seeker:   httpmw.NewCandidateAuthAllowHeader(),
		Internal: func(h http.Handler) http.Handler { return h },
		Admin:    func(h http.Handler) http.Handler { return h },
	}.Register(mux, off)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	cases := []struct {
		method, path string
		want         int
	}{
		{http.MethodGet, "/me/portfolio", http.StatusNotFound},
		{http.MethodPut, "/me/portfolio", http.StatusServiceUnavailable},
		{http.MethodPut, "/me/portfolio/photos", http.StatusServiceUnavailable},
		{http.MethodGet, "/portfolio/photos/x/full", http.StatusServiceUnavailable},
		{http.MethodGet, "/_internal/portfolio?profile_id=p", http.StatusServiceUnavailable},
	}
	for _, tc := range cases {
		req, _ := http.NewRequest(tc.method, srv.URL+tc.path, nil)
		req.Header.Set("X-Profile-ID", "prof_off")
		resp, err := http.DefaultClient.Do(req)
		s.Require().NoError(err)
		_ = resp.Body.Close()
		s.Equal(tc.want, resp.StatusCode, tc.method+" "+tc.path)
	}
}

// Files that fail to decode count toward the hourly limit: a file that
// claims a huge size and then fails cannot be retried without bound.
func (s *PortfolioSuite) TestUpload_FailedDecodesCountTowardTheHourlyLimit() {
	for i := 0; i < 5; i++ {
		resp := s.upload("prof_retry", []byte("%PDF-1.4 not a photo"))
		s.Equal(http.StatusUnsupportedMediaType, resp.StatusCode)
	}
	resp := s.upload("prof_retry", phonePhoto(s.T()))
	s.Equal(http.StatusTooManyRequests, resp.StatusCode)
	s.Empty(s.view("prof_retry").Photos, "attempt records never show")
}

// Removed photos and attempt records are purged once past the rate window;
// moderated rows stay as the record.
func (s *PortfolioSuite) TestUpload_PurgesOldRemovedRows() {
	gone := s.uploadOK("prof_purge")
	flagged := s.uploadOK("prof_purge")
	s.Equal(http.StatusNoContent, s.do(http.MethodDelete, "/me/portfolio/photos/"+gone.ID, "prof_purge", nil, "").StatusCode)
	s.Require().NoError(s.svc.Moderate(s.ctx, flagged.ID, "not theirs"))

	s.advance(2 * time.Hour)
	defer s.advance(-2 * time.Hour)
	resp := s.upload("prof_purge", phonePhotoN(s.T(), 30))
	s.Require().Equal(http.StatusCreated, resp.StatusCode, readAll(resp))

	var kinds []string
	s.Require().NoError(s.gdb.Unscoped().Model(&portfolio.Item{}).
		Where("profile_id = ? AND deleted_at IS NOT NULL", "prof_purge").Order("kind").Pluck("kind", &kinds).Error)
	s.Equal([]string{"attempt", "photo"}, kinds, "only the new attempt and the moderated photo remain removed")
	var modID string
	s.Require().NoError(s.gdb.Unscoped().Model(&portfolio.Item{}).
		Where("profile_id = ? AND kind = 'photo' AND deleted_at IS NOT NULL", "prof_purge").Pluck("id", &modID).Error)
	s.Equal(flagged.ID, modID)
}
