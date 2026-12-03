package placement

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	filesv1 "buf.build/gen/go/antinvestor/files/protocolbuffers/go/files/v1"
	"connectrpc.com/connect/v2"

	"github.com/stawi-opportunities/opportunities/pkg/archive"
)

// filesRefPrefix marks an object reference held by the files service.
const filesRefPrefix = "files:"

// FilesObjects is an archive.ObjectStore on the platform files service:
// private media, the owner profile as accessor, uploaded and read with this
// app's own service token (the uploader owns the media).
type FilesObjects struct {
	Store *FilesServiceStore
}

var _ archive.ObjectStore = (*FilesObjects)(nil)

func (f *FilesObjects) PutObject(ctx context.Context, key, owner, contentType string, body []byte) (string, error) {
	ref, err := f.Store.Put(ctx, owner, path.Base(key), contentType, body)
	if err != nil {
		return "", err
	}
	if ref.FileID == "" {
		return "", errors.New("placement: files upload returned no media id")
	}
	return filesRefPrefix + ref.FileID, nil
}

func mediaID(ref string) (string, error) {
	id, ok := strings.CutPrefix(ref, filesRefPrefix)
	if !ok || id == "" {
		return "", fmt.Errorf("placement: %q is not a files reference", ref)
	}
	return id, nil
}

func (f *FilesObjects) GetObject(ctx context.Context, ref string) ([]byte, error) {
	id, err := mediaID(ref)
	if err != nil {
		return nil, err
	}
	resp, err := f.Store.Client.GetContent(ctx, &filesv1.GetContentRequest{MediaId: id})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			return nil, archive.ErrNotFound
		}
		return nil, fmt.Errorf("placement: files get: %w", err)
	}
	return resp.GetContent(), nil
}

func (f *FilesObjects) DeleteObject(ctx context.Context, ref string) error {
	id, err := mediaID(ref)
	if err != nil {
		return err
	}
	_, err = f.Store.Client.DeleteContent(ctx, &filesv1.DeleteContentRequest{MediaId: id, HardDelete: true})
	if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		return fmt.Errorf("placement: files delete: %w", err)
	}
	return nil
}
