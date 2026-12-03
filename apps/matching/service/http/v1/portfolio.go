package v1

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
)

// Portfolio ("My work") routes. The seeker routes sit behind CandidateAuth,
// the internal one behind RequireServiceCaller (the Hire ATS), the admin
// ones behind RequireAdmin; the photo route is public but only serves a
// valid, unexpired signed URL of a live photo.

// maxPortfolioJSON bounds a PUT /me/portfolio body (20 work entries of
// ~1 KB, 10 links, 12 captions, with room for JSON overhead).
const maxPortfolioJSON = 64 << 10

func writePortfolioProblem(w http.ResponseWriter, status int, code, detail string, index int) {
	extra := map[string]any{"code": code}
	if index >= 0 {
		extra["index"] = index
	}
	httpmw.ProblemJSONExtra(w, status, code, detail, extra)
}

// writePortfolioError maps service errors to problem responses.
func writePortfolioError(w http.ResponseWriter, r *http.Request, err error) {
	if ve, ok := portfolio.IsValidation(err); ok {
		writePortfolioProblem(w, http.StatusBadRequest, ve.Code, ve.Message, ve.Index)
		return
	}
	switch {
	case errors.Is(err, portfolio.ErrNotFound):
		writePortfolioProblem(w, http.StatusNotFound, "not_found", "not found", -1)
	case errors.Is(err, portfolio.ErrModerated):
		writePortfolioProblem(w, http.StatusUnprocessableEntity, "removed_by_moderation", "this was removed by a moderator and cannot be added again", -1)
	case errors.Is(err, portfolio.ErrPhotoLimit):
		writePortfolioProblem(w, http.StatusUnprocessableEntity, "photo_limit", "you already have the most photos allowed; remove one first", -1)
	case errors.Is(err, portfolio.ErrRateLimited):
		writePortfolioProblem(w, http.StatusTooManyRequests, "rate_limited", "too many photos in the last hour; try again later", -1)
	case errors.Is(err, portfolio.ErrTooLarge):
		writePortfolioProblem(w, http.StatusRequestEntityTooLarge, "too_large", "the photo is too large", -1)
	case errors.Is(err, portfolio.ErrUnsupportedType):
		writePortfolioProblem(w, http.StatusUnsupportedMediaType, "unsupported_type", "only JPEG, PNG and WebP photos are accepted", -1)
	case errors.Is(err, portfolio.ErrInvalidImage):
		writePortfolioProblem(w, http.StatusUnprocessableEntity, "invalid_image", "the photo could not be read", -1)
	case errors.Is(err, portfolio.ErrStorageUnavailable):
		util.Log(r.Context()).WithError(err).Warn("portfolio: storage unavailable")
		writePortfolioProblem(w, http.StatusServiceUnavailable, "storage_unavailable", "photos cannot be saved right now", -1)
	default:
		util.Log(r.Context()).WithError(err).Error("portfolio: request failed")
		writePortfolioProblem(w, http.StatusBadGateway, "portfolio_failed", "could not load or save your work", -1)
	}
}

func writePortfolioJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	// Signed URLs inside: never cache the JSON in shared caches.
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// MyPortfolioHandler serves GET and PUT /me/portfolio.
func MyPortfolioHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.CandidateFromContext(ctx)
		switch r.Method {
		case http.MethodGet:
			v, err := svc.View(ctx, profileID)
			if err != nil {
				writePortfolioError(w, r, err)
				return
			}
			lim := svc.Limits
			v.Limits = &lim
			writePortfolioJSON(w, http.StatusOK, v)
		case http.MethodPut:
			body, err := io.ReadAll(io.LimitReader(r.Body, maxPortfolioJSON+1))
			if err != nil {
				writePortfolioProblem(w, http.StatusBadRequest, "body_read_failed", "could not read request body", -1)
				return
			}
			if len(body) > maxPortfolioJSON {
				writePortfolioProblem(w, http.StatusRequestEntityTooLarge, "too_large", "request body is too large", -1)
				return
			}
			var in portfolio.UpdateInput
			if err := json.Unmarshal(body, &in); err != nil {
				writePortfolioProblem(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON", -1)
				return
			}
			v, err := svc.Update(ctx, profileID, in)
			if err != nil {
				writePortfolioError(w, r, err)
				return
			}
			lim := svc.Limits
			v.Limits = &lim
			writePortfolioJSON(w, http.StatusOK, v)
		default:
			w.Header().Set("Allow", "GET, PUT")
			writePortfolioProblem(w, http.StatusMethodNotAllowed, "method_not_allowed", "use GET or PUT", -1)
		}
	}
}

// MyPortfolioPhotoUploadHandler serves PUT (and POST) /me/portfolio/photos
// with multipart field "file" (the browser auth runtime's upload shape).
func MyPortfolioPhotoUploadHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.CandidateFromContext(ctx)
		// Multipart overhead on top of the photo itself.
		r.Body = http.MaxBytesReader(w, r.Body, svc.Limits.MaxPhotoBytes+64<<10)
		if err := r.ParseMultipartForm(svc.Limits.MaxPhotoBytes + 64<<10); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writePortfolioProblem(w, http.StatusRequestEntityTooLarge, "too_large", "the photo is too large", -1)
				return
			}
			writePortfolioProblem(w, http.StatusBadRequest, "invalid_upload", "send the photo as multipart field \"file\"", -1)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()
		f, _, err := r.FormFile("file")
		if err != nil {
			writePortfolioProblem(w, http.StatusBadRequest, "file_required", "a photo file is required", -1)
			return
		}
		defer func() { _ = f.Close() }()
		body, err := readBounded(f, svc.Limits.MaxPhotoBytes)
		if err != nil {
			if errors.Is(err, errTooLarge) {
				writePortfolioProblem(w, http.StatusRequestEntityTooLarge, "too_large", "the photo is too large", -1)
				return
			}
			writePortfolioProblem(w, http.StatusBadRequest, "invalid_upload", "could not read the photo", -1)
			return
		}
		pv, err := svc.UploadPhoto(ctx, profileID, body)
		if err != nil {
			writePortfolioError(w, r, err)
			return
		}
		writePortfolioJSON(w, http.StatusCreated, map[string]any{"photo": pv})
	}
}

// MyPortfolioPhotoDeleteHandler serves DELETE /me/portfolio/photos/{id}.
func MyPortfolioPhotoDeleteHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if err := svc.DeletePhoto(ctx, httpmw.CandidateFromContext(ctx), r.PathValue("id")); err != nil {
			writePortfolioError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// InternalPortfolioHandler serves GET /_internal/portfolio?profile_id= to
// the Hire ATS, which has already checked that the profile applied (with
// consent) to a job of the calling employer.
func InternalPortfolioHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		profileID := strings.TrimSpace(r.URL.Query().Get("profile_id"))
		if profileID == "" {
			writePortfolioProblem(w, http.StatusBadRequest, "profile_id_required", "profile_id is required", -1)
			return
		}
		v, err := svc.ViewForService(r.Context(), profileID)
		if err != nil {
			writePortfolioError(w, r, err)
			return
		}
		writePortfolioJSON(w, http.StatusOK, v)
	}
}

// AdminPortfolioHandler serves GET /_admin/portfolio?profile_id= (review).
func AdminPortfolioHandler(svc *portfolio.Service) http.HandlerFunc {
	return InternalPortfolioHandler(svc)
}

// AdminPortfolioRemoveHandler serves DELETE /_admin/portfolio/items/{id}
// (?note=): moderation removal of a photo, work entry or link.
func AdminPortfolioRemoveHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		note := r.URL.Query().Get("note")
		if len([]rune(note)) > 500 {
			note = string([]rune(note)[:500])
		}
		if err := svc.Moderate(r.Context(), r.PathValue("id"), note); err != nil {
			writePortfolioError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// PortfolioPhotoHandler serves GET /portfolio/photos/{id}/{variant}?exp=&sig=.
// No session: the signed URL is the capability. Anything wrong answers 404
// so the route does not reveal which photo ids exist.
func PortfolioPhotoHandler(svc *portfolio.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, variant := r.PathValue("id"), r.PathValue("variant")
		q := r.URL.Query()
		if svc.Signer == nil || !svc.Signer.Verify(id, variant, q.Get("exp"), q.Get("sig")) {
			http.NotFound(w, r)
			return
		}
		b, err := svc.PhotoBytes(r.Context(), id, variant)
		if err != nil {
			if !errors.Is(err, portfolio.ErrNotFound) {
				util.Log(r.Context()).WithError(err).Warn("portfolio: photo read failed")
				http.Error(w, "unavailable", http.StatusBadGateway)
				return
			}
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "image/jpeg")
		h.Set("Cache-Control", "private, max-age=600")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Disposition", "inline")
		h.Set("X-Robots-Tag", "noindex, nofollow, noimageindex")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		_, _ = w.Write(b)
	}
}

// PortfolioRoutes holds the middleware each portfolio route group needs.
type PortfolioRoutes struct {
	// Seeker wraps /me/portfolio* (CandidateAuth).
	Seeker func(http.Handler) http.Handler
	// Internal wraps /_internal/portfolio (RequireServiceCaller: the ATS).
	Internal func(http.Handler) http.Handler
	// Admin wraps /_admin/portfolio* (RequireAdmin).
	Admin func(http.Handler) http.Handler
}

// Register mounts the portfolio routes on mux. Without a URL signer (no
// dedicated signing key) the feature is off: GET /me/portfolio answers 404
// so the seeker UI hides the tab, every other route answers 503.
func (pr PortfolioRoutes) Register(mux *http.ServeMux, svc *portfolio.Service) {
	if svc == nil || svc.Signer == nil {
		off := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writePortfolioProblem(w, http.StatusServiceUnavailable, "portfolio_disabled", "showing your work is not available yet", -1)
		})
		mux.Handle("GET /me/portfolio", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writePortfolioProblem(w, http.StatusNotFound, "portfolio_disabled", "showing your work is not available yet", -1)
		}))
		for _, route := range []string{"PUT /me/portfolio", "PUT /me/portfolio/photos", "POST /me/portfolio/photos",
			"DELETE /me/portfolio/photos/{id}", "GET /portfolio/photos/{id}/{variant}", "GET /_internal/portfolio",
			"GET /_admin/portfolio", "DELETE /_admin/portfolio/items/{id}"} {
			mux.Handle(route, off)
		}
		return
	}
	mine := pr.Seeker(MyPortfolioHandler(svc))
	upload := pr.Seeker(MyPortfolioPhotoUploadHandler(svc))
	mux.Handle("GET /me/portfolio", mine)
	mux.Handle("PUT /me/portfolio", mine)
	mux.Handle("PUT /me/portfolio/photos", upload)
	mux.Handle("POST /me/portfolio/photos", upload)
	mux.Handle("DELETE /me/portfolio/photos/{id}", pr.Seeker(MyPortfolioPhotoDeleteHandler(svc)))
	// Public, but serves only a valid signed URL of a live photo.
	mux.Handle("GET /portfolio/photos/{id}/{variant}", PortfolioPhotoHandler(svc))
	mux.Handle("GET /_internal/portfolio", pr.Internal(InternalPortfolioHandler(svc)))
	mux.Handle("GET /_admin/portfolio", pr.Admin(AdminPortfolioHandler(svc)))
	mux.Handle("DELETE /_admin/portfolio/items/{id}", pr.Admin(AdminPortfolioRemoveHandler(svc)))
}
