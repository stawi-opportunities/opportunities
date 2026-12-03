package whatsappbot

import (
	"crypto/sha256"
	"strconv"
	"time"

	"github.com/rs/xid"
)

// DerivedID is a stable xid for the n-th message derived from parent (an
// inbound notification id): a rerun of the same inbound message produces
// the same ids, and service-notification stores a repeated id once. The
// timestamp part is the parent's (service-notification reads created_at
// from an xid), falling back to now for a parent that is not an xid.
func DerivedID(parent, purpose string, n int) string {
	var raw [12]byte
	sum := sha256.Sum256([]byte(purpose + ":" + strconv.Itoa(n) + ":" + parent))
	copy(raw[:], sum[:])
	if p, err := xid.FromString(parent); err == nil {
		copy(raw[:4], p[:4])
	} else {
		now := xid.NewWithTime(time.Now())
		copy(raw[:4], now[:4])
	}
	id, _ := xid.FromBytes(raw[:])
	return id.String()
}
