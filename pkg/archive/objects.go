package archive

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ObjectStore keeps private objects. Unlike the content-addressed raw
// archive, objects can be deleted, so it suits data a person may remove
// (portfolio photos). PutObject takes a suggested key and returns the
// reference to read and delete it by (a bucket store returns the key; a
// store that names objects itself returns its own id).
type ObjectStore interface {
	// owner is the platform profile id the object belongs to (stores with
	// per-object access lists grant it; bucket stores ignore it).
	PutObject(ctx context.Context, key, owner, contentType string, body []byte) (ref string, err error)
	// GetObject returns ErrNotFound when the object does not exist.
	GetObject(ctx context.Context, ref string) ([]byte, error)
	// DeleteObject is idempotent: a missing object is not an error.
	DeleteObject(ctx context.Context, ref string) error
}

// S3ObjectsConfig configures an S3-compatible bucket (Cloudflare R2 in
// production). Endpoint overrides the R2 account endpoint (tests point it
// at MinIO, which also needs path-style addressing).
type S3ObjectsConfig struct {
	AccountID       string
	AccessKeyID     string
	SecretAccessKey string
	Bucket          string
	Endpoint        string
	PathStyle       bool
}

// S3Objects is an ObjectStore on an S3-compatible bucket.
type S3Objects struct {
	client *s3.Client
	bucket string
}

var _ ObjectStore = (*S3Objects)(nil)

// NewS3Objects builds the store. It does no I/O.
func NewS3Objects(cfg S3ObjectsConfig) *S3Objects {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfg.AccountID)
	}
	client := s3.New(s3.Options{
		Region:       "auto",
		Credentials:  awscreds.NewStaticCredentialsProvider(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		BaseEndpoint: aws.String(endpoint),
		UsePathStyle: cfg.PathStyle,
	})
	return &S3Objects{client: client, bucket: cfg.Bucket}
}

func (o *S3Objects) PutObject(ctx context.Context, key, _, contentType string, body []byte) (string, error) {
	_, err := o.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(o.bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(body),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", fmt.Errorf("archive: put object: %w", err)
	}
	return key, nil
}

func (o *S3Objects) GetObject(ctx context.Context, key string) ([]byte, error) {
	out, err := o.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(key)})
	if err != nil {
		if isNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("archive: get object: %w", err)
	}
	defer func() { _ = out.Body.Close() }()
	body, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, fmt.Errorf("archive: read object: %w", err)
	}
	return body, nil
}

func (o *S3Objects) DeleteObject(ctx context.Context, key string) error {
	_, err := o.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(o.bucket), Key: aws.String(key)})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("archive: delete object: %w", err)
	}
	return nil
}

// FakeObjects is an in-memory ObjectStore for tests.
type FakeObjects struct {
	mu      sync.Mutex
	objects map[string][]byte
	// FailPut makes PutObject fail (storage outage tests).
	FailPut bool
}

var _ ObjectStore = (*FakeObjects)(nil)

func NewFakeObjects() *FakeObjects { return &FakeObjects{objects: map[string][]byte{}} }

func (f *FakeObjects) PutObject(_ context.Context, key, _, _ string, body []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailPut {
		return "", fmt.Errorf("archive: fake put failure")
	}
	f.objects[key] = append([]byte(nil), body...)
	return key, nil
}

func (f *FakeObjects) GetObject(_ context.Context, key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), b...), nil
}

func (f *FakeObjects) DeleteObject(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
	return nil
}

// Keys lists stored keys (tests).
func (f *FakeObjects) Keys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.objects))
	for k := range f.objects {
		out = append(out, k)
	}
	return out
}
