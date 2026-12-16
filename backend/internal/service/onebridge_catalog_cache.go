package service

import (
	"context"
	"time"
)

// ModelCatalogCache shares the gateway's atomic session bindings, group
// breakers and published catalog revisions across gateway instances.
type ModelCatalogCache interface {
	GatewayStickySessionCompareCache
	GetSessionAccountID(ctx context.Context, groupID int64, sessionHash string) (int64, error)
	CircuitOpen(ctx context.Context, group int64) (bool, error)
	ObserveGroup(ctx context.Context, group int64, failed bool, threshold int, cooldown time.Duration) (bool, error)
	PublishCatalog(ctx context.Context, version int64)
	// WatchCatalog blocks until cancellation or the subscription closes.
	WatchCatalog(ctx context.Context, notify func(int64))
}
