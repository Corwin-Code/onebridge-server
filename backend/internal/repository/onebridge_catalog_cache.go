package repository

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const catalogTopic = "onebridge:catalog:published"

func NewModelCatalogCache(rdb *redis.Client) service.ModelCatalogCache {
	return &gatewayCache{rdb: rdb}
}

// Revisions are hints for connected clients. An already committed price
// remains authoritative even when delivery fails.
func (c *gatewayCache) PublishCatalog(ctx context.Context, version int64) {
	if err := c.rdb.Publish(ctx, catalogTopic, version).Err(); err != nil {
		slog.Warn("OneBridge catalog notification failed", "version", version)
	}
}

func (c *gatewayCache) WatchCatalog(ctx context.Context, notify func(int64)) {
	sub := c.rdb.Subscribe(ctx, catalogTopic)
	defer func() {
		if err := sub.Close(); err != nil {
			slog.Warn("OneBridge catalog subscription close failed")
		}
	}()
	messages := sub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-messages:
			if !ok {
				return
			}
			if v, err := strconv.ParseInt(msg.Payload, 10, 64); err == nil {
				notify(v)
			}
		}
	}
}
