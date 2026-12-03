package placement

import (
	"context"
	"errors"
	"testing"

	"buf.build/gen/go/antinvestor/files/connectrpc/go/v2/files/v1/filesv1connect"
	filesv1 "buf.build/gen/go/antinvestor/files/protocolbuffers/go/files/v1"
	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
)

type fakeFilesClient struct {
	filesv1connect.FilesServiceClient
	content map[string][]byte
	deleted []string
}

func (f *fakeFilesClient) GetContent(_ context.Context, req *filesv1.GetContentRequest) (*filesv1.GetContentResponse, error) {
	b, ok := f.content[req.GetMediaId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no such media")
	}
	return &filesv1.GetContentResponse{Content: b}, nil
}

func (f *fakeFilesClient) DeleteContent(_ context.Context, req *filesv1.DeleteContentRequest) (*filesv1.DeleteContentResponse, error) {
	if !req.GetHardDelete() {
		return nil, errors.New("portfolio deletes must be hard deletes")
	}
	f.deleted = append(f.deleted, req.GetMediaId())
	if _, ok := f.content[req.GetMediaId()]; !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no such media")
	}
	delete(f.content, req.GetMediaId())
	return &filesv1.DeleteContentResponse{}, nil
}

func TestFilesObjects_GetAndDeleteByReference(t *testing.T) {
	fc := &fakeFilesClient{content: map[string][]byte{"m1": []byte("jpeg")}}
	o := &FilesObjects{Store: &FilesServiceStore{Client: fc}}

	b, err := o.GetObject(t.Context(), "files:m1")
	require.NoError(t, err)
	require.Equal(t, []byte("jpeg"), b)

	_, err = o.GetObject(t.Context(), "files:gone")
	require.ErrorIs(t, err, archive.ErrNotFound)
	_, err = o.GetObject(t.Context(), "portfolio/abc/full.jpg")
	require.Error(t, err, "a bucket key is not a files reference")

	require.NoError(t, o.DeleteObject(t.Context(), "files:m1"))
	require.NoError(t, o.DeleteObject(t.Context(), "files:m1"), "deleting twice is not an error")
	require.Equal(t, []string{"m1", "m1"}, fc.deleted)
}
