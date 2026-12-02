package v1

import "context"

// SetEmptyStateAfterFirstRead installs the test hook that runs between the
// empty state's first shortlist read and the first-match mark.
func SetEmptyStateAfterFirstRead(f func(ctx context.Context, matchKey string)) func() {
	prev := emptyStateAfterFirstRead
	emptyStateAfterFirstRead = f
	return func() { emptyStateAfterFirstRead = prev }
}
