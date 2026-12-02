// Package pagetoken is keyset pagination for list RPCs ordered by id
// descending (Frame ids are xids, so id order is creation order). A page
// token is the opaque, URL-safe form of the last id of the previous page.
package pagetoken

import (
	"encoding/base64"
	"errors"

	"github.com/rs/xid"
)

// ErrInvalid means a page token was not issued by Encode.
var ErrInvalid = errors.New("invalid page token")

// Default and Max page sizes.
const (
	DefaultSize = 50
	MaxSize     = 200
)

// Size clamps a requested page size to 1..MaxSize (0 means DefaultSize).
func Size(requested int32) int {
	switch {
	case requested <= 0:
		return DefaultSize
	case requested > MaxSize:
		return MaxSize
	default:
		return int(requested)
	}
}

// Encode returns the token that continues after lastID.
func Encode(lastID string) string {
	if lastID == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(lastID))
}

// Decode returns the id a token continues after; "" for an empty token.
func Decode(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", ErrInvalid
	}
	if _, err := xid.FromString(string(raw)); err != nil {
		return "", ErrInvalid
	}
	return string(raw), nil
}

// Next is the token for the page after rows when the page is full: the
// caller fetched size+1 rows; ids are the ids of the fetched rows. It
// returns how many rows to keep and the next token ("" on the last page).
func Next(ids []string, size int) (keep int, next string) {
	if len(ids) <= size {
		return len(ids), ""
	}
	return size, Encode(ids[size-1])
}
