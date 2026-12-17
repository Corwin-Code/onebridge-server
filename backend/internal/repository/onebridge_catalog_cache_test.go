package repository

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestModelCatalogNotifications(t *testing.T) {
	server := miniredis.RunT(t)
	pub := redis.NewClient(&redis.Options{Addr: server.Addr()})
	sub := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() {
		_ = pub.Close()
		_ = sub.Close()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	revisions := make(chan int64, 1)
	go func() {
		defer close(done)
		NewModelCatalogCache(sub).WatchCatalog(ctx, func(v int64) { revisions <- v })
	}()
	require.Eventually(t, func() bool {
		return server.PubSubNumSub(catalogTopic)[catalogTopic] == 1
	}, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, pub.Publish(ctx, catalogTopic, "malformed").Err())
	NewModelCatalogCache(pub).PublishCatalog(ctx, 42)
	select {
	case v := <-revisions:
		require.Equal(t, int64(42), v)
	case <-time.After(3 * time.Second):
		t.Fatal("missing catalog revision")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("catalog subscription did not stop")
	}
}
