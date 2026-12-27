package tests

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	filesv1connect "buf.build/gen/go/antinvestor/files/connectrpc/go/v2/files/v1/filesv1connect"
	filesv1 "buf.build/gen/go/antinvestor/files/protocolbuffers/go/files/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
)

type fakeFilesUploadServer struct {
	filesv1connect.UnimplementedFilesServiceHandler
	meta *filesv1.UploadMetadata
	body []byte
	idem string
}

func (f *fakeFilesUploadServer) UploadContent(
	_ context.Context, stream filesv1connect.FilesServiceUploadContentServerStream,
) (*filesv1.UploadContentResponse, error) {
	for {
		req, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if m := req.GetMetadata(); m != nil {
			f.meta = m
			f.idem = req.GetIdempotencyKey()
		}
		f.body = append(f.body, req.GetChunk()...)
	}
	return &filesv1.UploadContentResponse{
		MediaId: "media-123", ServerName: "service_file",
		ContentUri: "mxc://service_file/media-123",
	}, nil
}

func TestFilesCompanyLogos_StorePublicMedia(t *testing.T) {
	files := &fakeFilesUploadServer{}
	server := connect.NewServer()
	filesv1connect.RegisterFilesServiceHandler(server, files)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := filesv1connect.NewFilesServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL)))

	logos := business.FilesCompanyLogos{
		Client: cli, PublicBaseURL: "https://api.stawi.org/files/v1/public/media",
	}
	data := fakeLogoPNG()
	url, err := logos.Store(context.Background(), "brand.png", "image/png", data)
	require.NoError(t, err)
	require.Equal(t, "https://api.stawi.org/files/v1/public/media/service_file/media-123", url)
	require.NotNil(t, files.meta)
	require.Equal(t, filesv1.MediaMetadata_VISIBILITY_PUBLIC, files.meta.GetVisibility())
	require.Equal(t, "image/png", files.meta.GetContentType())
	require.Equal(t, "brand.png", files.meta.GetFilename())
	require.EqualValues(t, len(data), files.meta.GetTotalSize())
	require.Equal(t, data, files.body)
	require.True(t, strings.HasPrefix(files.idem, "company-logo-"), "idempotency key derives from content")
	require.True(t, logos.StoredURL(url))
	require.False(t, logos.StoredURL("https://cdn.example/logo.png"))
}
