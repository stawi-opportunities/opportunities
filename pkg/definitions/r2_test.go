package definitions_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/definitions"
)

type fakeR2Object struct {
	body []byte
	etag string
}

type fakeR2 struct {
	mu      sync.Mutex
	objects map[string]fakeR2Object
	lists   int
	server  *httptest.Server
}

func newFakeR2(t *testing.T) *fakeR2 {
	t.Helper()
	f := &fakeR2{objects: make(map[string]fakeR2Object)}
	f.server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeR2) put(key, etag string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = fakeR2Object{body: body, etag: etag}
}

func (f *fakeR2) listCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

func (f *fakeR2) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	path := strings.Trim(r.URL.Path, "/")
	if path == "test-bucket" && r.URL.Query().Get("list-type") == "2" {
		f.lists++
		prefix := r.URL.Query().Get("prefix")
		keys := make([]string, 0, len(f.objects))
		for key := range f.objects {
			if strings.HasPrefix(key, prefix) {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)

		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
		b.WriteString(`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
		fmt.Fprintf(&b, "<Name>test-bucket</Name><Prefix>%s</Prefix>", prefix)
		fmt.Fprintf(&b, "<KeyCount>%d</KeyCount><MaxKeys>1000</MaxKeys><IsTruncated>false</IsTruncated>", len(keys))
		for _, key := range keys {
			obj := f.objects[key]
			fmt.Fprintf(&b,
				`<Contents><Key>%s</Key><LastModified>2027-01-01T00:00:00.000Z</LastModified><ETag>"%s"</ETag><Size>%d</Size></Contents>`,
				key, obj.etag, len(obj.body))
		}
		b.WriteString(`</ListBucketResult>`)
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(b.String()))
		return
	}

	if strings.HasPrefix(path, "test-bucket/") {
		key := strings.TrimPrefix(path, "test-bucket/")
		obj, ok := f.objects[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", `"`+obj.etag+`"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.body)))
		_, _ = w.Write(obj.body)
		return
	}
	http.NotFound(w, r)
}

func newR2Loader(t *testing.T, f *fakeR2, interval time.Duration) *definitions.R2Loader {
	t.Helper()
	client := s3.New(s3.Options{
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider("test", "test", ""),
		BaseEndpoint: aws.String(f.server.URL),
		UsePathStyle: true,
	})
	return definitions.NewR2Loader(definitions.R2Config{
		Client:          client,
		Bucket:          "test-bucket",
		Prefix:          "definitions",
		RefreshInterval: interval,
	})
}

func TestR2Loader_StartPopulatesAndLoopRefreshesUntilContextCancel(t *testing.T) {
	f := newFakeR2(t)
	f.put("definitions/kind/job.yaml", "e1", []byte("v1"))
	loader := newR2Loader(t, f, 15*time.Millisecond)
	ctx := context.Background()

	require.NoError(t, loader.Start(ctx))
	body, version, err := loader.Get(ctx, definitions.TypeKind, "job")
	require.NoError(t, err)
	require.Equal(t, "v1", string(body))
	require.Equal(t, "e1", version)

	// Start performs only the initial fetch; the refresh loop is registered
	// by the service through background.Option.
	beforeLoop := f.listCount()
	f.put("definitions/kind/job.yaml", "e2", []byte("v2"))
	time.Sleep(2 * 15 * time.Millisecond)
	require.Equal(t, beforeLoop, f.listCount(), "Start must not spawn the refresh loop")

	loopCtx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- background.Consumer(loader.Loop())(loopCtx) }()

	require.Eventually(t, func() bool {
		body, version, err := loader.Get(ctx, definitions.TypeKind, "job")
		return err == nil && string(body) == "v2" && version == "e2"
	}, 3*time.Second, 5*time.Millisecond, "loop should refresh the changed definition")

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "context cancellation is a clean loop shutdown")
	case <-time.After(3 * time.Second):
		t.Fatal("refresh loop did not stop after context cancellation")
	}

	stoppedAt := f.listCount()
	f.put("definitions/kind/job.yaml", "e3", []byte("v3"))
	time.Sleep(3 * 15 * time.Millisecond)
	require.Equal(t, stoppedAt, f.listCount(), "loop must not refresh after shutdown")
	body, _, err = loader.Get(ctx, definitions.TypeKind, "job")
	require.NoError(t, err)
	require.Equal(t, "v2", string(body))
}

func TestR2Loader_StopStopsTheLoop(t *testing.T) {
	f := newFakeR2(t)
	f.put("definitions/kind/job.yaml", "e1", []byte("v1"))
	loader := newR2Loader(t, f, 10*time.Millisecond)
	ctx := context.Background()
	require.NoError(t, loader.Start(ctx))

	startedAt := f.listCount()
	done := make(chan error, 1)
	go func() { done <- background.Consumer(loader.Loop())(ctx) }()

	require.Eventually(t, func() bool { return f.listCount() > startedAt }, 2*time.Second, 5*time.Millisecond)
	loader.Stop()
	loader.Stop() // idempotent
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("refresh loop did not stop after Stop")
	}

	stoppedAt := f.listCount()
	f.put("definitions/kind/job.yaml", "e2", []byte("v2"))
	time.Sleep(3 * 10 * time.Millisecond)
	require.Equal(t, stoppedAt, f.listCount(), "loop must not refresh after Stop")
}
