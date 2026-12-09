package portfolio

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// ErrStorageUnavailable means photo storage or URL signing is not configured.
var ErrStorageUnavailable = errors.New("portfolio: photo storage is not available")

// Service is the portfolio business layer.
type Service struct {
	Repo    Repository
	Objects archive.ObjectStore
	Signer  *Signer
	Limits  Limits
	Now     func() time.Time
	// decodes bounds concurrent image decodes per process (one decode of a
	// 24 MP photo holds about 100 MB).
	decodes chan struct{}
}

// NewService wires the service. objects or signer may be nil: text still
// works and photo calls answer ErrStorageUnavailable.
func NewService(repo Repository, objects archive.ObjectStore, signer *Signer, limits Limits) *Service {
	return &Service{Repo: repo, Objects: objects, Signer: signer, Limits: limits, Now: time.Now, decodes: make(chan struct{}, 1)}
}

// PhotoView is a photo as the owner or an employer sees it.
type PhotoView struct {
	ID       string `json:"id"`
	Caption  string `json:"caption"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	URL      string `json:"url"`
	ThumbURL string `json:"thumb_url"`
}

// WorkView is a past-work entry.
type WorkView struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Where       string `json:"where"`
	When        string `json:"when"`
	Description string `json:"description"`
}

// LinkView is a link to the seeker's work.
type LinkView struct {
	ID    string `json:"id"`
	URL   string `json:"url"`
	Label string `json:"label"`
}

// View is a whole portfolio.
type View struct {
	Photos []PhotoView `json:"photos"`
	Work   []WorkView  `json:"work"`
	Links  []LinkView  `json:"links"`
	Limits *Limits     `json:"limits,omitempty"`
}

// Empty reports whether the portfolio has nothing to show.
func (v *View) Empty() bool { return len(v.Photos) == 0 && len(v.Work) == 0 && len(v.Links) == 0 }

func (s *Service) photoView(it Item) PhotoView {
	pv := PhotoView{ID: it.ID, Caption: it.Caption, Width: it.Width, Height: it.Height}
	if s.Signer != nil {
		pv.URL = s.Signer.URL(it.ID, VariantFull)
		pv.ThumbURL = s.Signer.URL(it.ID, VariantThumb)
	}
	return pv
}

// View returns the owner's live portfolio with freshly signed photo URLs.
func (s *Service) View(ctx context.Context, profileID string) (*View, error) {
	items, err := s.Repo.List(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return s.view(items), nil
}

// ViewForService is View read in the service scope: the Hire ATS (which has
// checked the seeker applied to the employer with consent) and admins.
func (s *Service) ViewForService(ctx context.Context, profileID string) (*View, error) {
	items, err := s.Repo.ListForService(ctx, profileID)
	if err != nil {
		return nil, err
	}
	return s.view(items), nil
}

func (s *Service) view(items []Item) *View {
	v := &View{Photos: []PhotoView{}, Work: []WorkView{}, Links: []LinkView{}}
	for _, it := range items {
		switch it.Kind {
		case KindPhoto:
			if s.Signer == nil {
				continue // cannot be shown without a URL
			}
			v.Photos = append(v.Photos, s.photoView(it))
		case KindWork:
			v.Work = append(v.Work, WorkView{ID: it.ID, Title: it.Title, Where: it.Place, When: it.Period, Description: it.Description})
		case KindLink:
			v.Links = append(v.Links, LinkView{ID: it.ID, URL: it.URL, Label: it.Label})
		}
	}
	return v
}

// ObjectKeys returns the suggested storage keys of a photo. The profile id is hashed
// so object names carry no identifier.
func ObjectKeys(profileID, photoID string) (full, thumb string) {
	sum := sha256.Sum256([]byte(profileID))
	prefix := "portfolio/" + hex.EncodeToString(sum[:])[:24] + "/" + photoID + "/"
	return prefix + "full.jpg", prefix + "thumb.jpg"
}

// UploadPhoto checks the limits, re-encodes the photo (stripping all
// metadata), stores it privately and records it.
func (s *Service) UploadPhoto(ctx context.Context, profileID string, body []byte) (*PhotoView, error) {
	if s.Objects == nil || s.Signer == nil {
		return nil, ErrStorageUnavailable
	}
	since := s.Now().Add(-time.Hour)
	// Reserved before decoding, so files that fail to decode count too.
	if err := s.Repo.ReserveUpload(ctx, profileID, s.Limits.MaxPhotos, s.Limits.UploadsPerHour, since); err != nil {
		return nil, err
	}
	select {
	case s.decodes <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	p, err := s.Limits.ProcessImage(body)
	<-s.decodes
	if err != nil {
		return nil, err
	}

	id := domain.NewID()
	fullKey, thumbKey := ObjectKeys(profileID, id)
	fullKey, err = s.Objects.PutObject(ctx, fullKey, profileID, "image/jpeg", p.Full)
	if err != nil {
		return nil, errors.Join(ErrStorageUnavailable, err)
	}
	thumbKey, err = s.Objects.PutObject(ctx, thumbKey, profileID, "image/jpeg", p.Thumb)
	if err != nil {
		s.deleteObjects(ctx, fullKey)
		return nil, errors.Join(ErrStorageUnavailable, err)
	}
	sum := sha256.Sum256(p.Full)
	it := &Item{
		ProfileID: profileID, ObjectKey: fullKey, ThumbKey: thumbKey,
		Width: p.Width, Height: p.Height, SizeBytes: int64(len(p.Full)),
		ContentHash: hex.EncodeToString(sum[:]),
	}
	it.ID = id
	if err := s.Repo.CreatePhoto(ctx, it, s.Limits.MaxPhotos); err != nil {
		s.deleteObjects(ctx, fullKey, thumbKey)
		return nil, err
	}
	pv := s.photoView(*it)
	return &pv, nil
}

// UpdateInput is the seeker's text edit.
type UpdateInput struct {
	Photos []PhotoInput `json:"photos"`
	Work   []WorkInput  `json:"work"`
	Links  []LinkInput  `json:"links"`
}

// Update validates and saves captions, photo order, work entries and links.
func (s *Service) Update(ctx context.Context, profileID string, in UpdateInput) (*View, error) {
	if len(in.Photos) > s.Limits.MaxPhotos {
		return nil, invalid("unknown_photo", -1, "at most %d photos", s.Limits.MaxPhotos)
	}
	photos := make([]PhotoInput, 0, len(in.Photos))
	for i, p := range in.Photos {
		c, err := s.Limits.CleanCaption(p.Caption, i)
		if err != nil {
			return nil, err
		}
		photos = append(photos, PhotoInput{ID: p.ID, Caption: c})
	}
	work, err := s.Limits.CleanWork(in.Work)
	if err != nil {
		return nil, err
	}
	links, err := s.Limits.CleanLinks(in.Links)
	if err != nil {
		return nil, err
	}
	if err := s.Repo.ReplaceText(ctx, profileID, photos, work, links); err != nil {
		if errors.Is(err, ErrUnknownItem) {
			return nil, invalid("unknown_photo", -1, "a photo in the list does not exist (it may have been removed)")
		}
		return nil, err
	}
	return s.View(ctx, profileID)
}

// DeletePhoto removes the owner's photo and its stored objects.
func (s *Service) DeletePhoto(ctx context.Context, profileID, id string) error {
	it, err := s.Repo.DeletePhoto(ctx, profileID, id)
	if err != nil {
		return err
	}
	s.deleteObjects(ctx, it.ObjectKey, it.ThumbKey)
	return nil
}

// Erase removes the whole portfolio of a profile for good (account
// deletion): first every stored photo object, then every row, removed and
// moderated ones included. A photo object that cannot be deleted stops the
// erase with an error before any row goes, so calling it again finishes it.
func (s *Service) Erase(ctx context.Context, profileID string) (int64, error) {
	items, err := s.Repo.ListAll(ctx, profileID)
	if err != nil {
		return 0, err
	}
	for _, it := range items {
		if it.Kind != KindPhoto {
			continue
		}
		for _, k := range []string{it.ObjectKey, it.ThumbKey} {
			if k == "" {
				continue
			}
			if s.Objects == nil {
				return 0, fmt.Errorf("portfolio: erase photo %s: %w", it.ID, ErrStorageUnavailable)
			}
			if err := s.Objects.DeleteObject(ctx, k); err != nil && !errors.Is(err, archive.ErrNotFound) {
				return 0, fmt.Errorf("portfolio: erase photo %s: %w", it.ID, err)
			}
		}
	}
	return s.Repo.Erase(ctx, profileID)
}

// Moderate removes any item (admin) and, for a photo, its objects.
func (s *Service) Moderate(ctx context.Context, id, note string) error {
	it, err := s.Repo.Moderate(ctx, id, CleanText(note, false), s.Now().UTC())
	if err != nil {
		return err
	}
	if it.Kind == KindPhoto {
		s.deleteObjects(ctx, it.ObjectKey, it.ThumbKey)
	}
	util.Log(ctx).WithField("item_id", id).WithField("kind", it.Kind).Info("portfolio: item removed by moderation")
	return nil
}

// PhotoBytes returns a live photo variant. The caller has verified the
// signed URL; this re-checks the photo was not removed since it was signed.
func (s *Service) PhotoBytes(ctx context.Context, id, variant string) ([]byte, error) {
	if s.Objects == nil {
		return nil, ErrStorageUnavailable
	}
	it, err := s.Repo.GetPhoto(ctx, id)
	if err != nil {
		return nil, err
	}
	key := it.ObjectKey
	if variant == VariantThumb {
		key = it.ThumbKey
	}
	b, err := s.Objects.GetObject(ctx, key)
	if errors.Is(err, archive.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("portfolio: read photo: %w", err)
	}
	return b, nil
}

// deleteObjects is best effort: a removed row is never served, so a
// leftover object is unreachable; it is logged for cleanup.
func (s *Service) deleteObjects(ctx context.Context, keys ...string) {
	if s.Objects == nil {
		return
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if err := s.Objects.DeleteObject(ctx, k); err != nil {
			util.Log(ctx).WithError(err).WithField("key", k).Warn("portfolio: object delete failed")
		}
	}
}
