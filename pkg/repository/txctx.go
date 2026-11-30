package repository

import (
	"context"

	"gorm.io/gorm"
)

type txKey struct{}

// WithTx returns ctx carrying tx: every DB func wrapped by TxAware then runs
// its statements in tx. It lets a caller put several repositories' writes
// (a change and its audit row) in one transaction without threading tx
// through every method.
func WithTx(ctx context.Context, tx *gorm.DB) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

// TxAware wraps a pool's DB func: inside a WithTx context it returns the
// context's transaction, otherwise the pool's connection as before.
func TxAware(db func(ctx context.Context, readOnly bool) *gorm.DB) func(ctx context.Context, readOnly bool) *gorm.DB {
	return func(ctx context.Context, readOnly bool) *gorm.DB {
		if tx, ok := ctx.Value(txKey{}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
		return db(ctx, readOnly)
	}
}
