package service

import "context"

// ModelCatalogCache carries each published revision of the model catalog to
// the other instances of the gateway.
type ModelCatalogCache interface {
	PublishCatalog(ctx context.Context, version int64)
	// WatchCatalog blocks until cancellation or the subscription closes.
	WatchCatalog(ctx context.Context, notify func(int64))
}
