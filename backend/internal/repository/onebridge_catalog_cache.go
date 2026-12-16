package repository

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const catalogTopic = "onebridge:catalog:published"

func NewModelCatalogCache(rdb *redis.Client) service.ModelCatalogCache {
	return &gatewayCache{rdb: rdb}
}

func (c *gatewayCache) CircuitOpen(ctx context.Context, group int64) (bool, error) {
	open, err := c.rdb.Exists(ctx, circuitKey(group)+":open").Result()
	return open != 0, err
}

func circuitKey(group int64) string { return "onebridge:group:{" + strconv.FormatInt(group, 10) + "}" }

// All instances share the streak. A late success cannot reopen a cooling group.
// No inferences are issued to probe recovery.
var updateBreaker = redis.NewScript(`
 if redis.call("EXISTS",KEYS[1])==1 then return 1 end
 if ARGV[1]=="ok" then redis.call("DEL",KEYS[2]);return 0 end
 if redis.call("INCR",KEYS[2])>=tonumber(ARGV[2]) then
   redis.call("SET",KEYS[1],"1","PX",ARGV[3])
   redis.call("DEL",KEYS[2])
   return 1
 end
 return 0`)

func (c *gatewayCache) ObserveGroup(ctx context.Context, group int64, failed bool, threshold int, cooldown time.Duration) (bool, error) {
	key := circuitKey(group)
	result := "ok"
	if failed {
		result = "fail"
	}
	n, err := updateBreaker.Run(ctx, c.rdb, []string{key + ":open", key + ":streak"}, result, threshold, cooldown.Milliseconds()).Int()
	return n == 1, err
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
