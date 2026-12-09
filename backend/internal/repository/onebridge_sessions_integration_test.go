//go:build integration

package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestOneBridgeSlidingSession(t *testing.T) {
	url := os.Getenv("ONEBRIDGE_TEST_REDIS_URL")
	if url == "" {
		t.Skip("requires disposable Redis")
	}
	options, e := redis.ParseURL(url)
	require.NoError(t, e)
	rdb := redis.NewClient(options)
	defer rdb.Close()
	c := &refreshTokenCache{rdb: rdb}
	ctx := context.Background()
	id := uuid.NewString()
	hash := uuid.NewString()
	second := uuid.NewString()
	data := &service.RefreshTokenData{FamilyID: id, UserID: 17, ExpiresAt: time.Now().Add(time.Hour)}
	require.NoError(t, c.StoreSlidingRefresh(ctx, hash, data, time.Second*2, time.Time{}))
	ok, e := c.CheckSession(ctx, id, 17, false, time.Hour)
	require.NoError(t, e)
	require.True(t, ok)
	require.Less(t, rdb.PTTL(ctx, currentFamily+id).Val(), 3*time.Second)
	ok, e = c.CheckSession(ctx, id, 17, true, time.Hour)
	require.NoError(t, e)
	require.True(t, ok)
	require.Greater(t, rdb.PTTL(ctx, refreshTokenKey(hash)).Val(), 59*time.Minute)
	rdb.PExpire(ctx, currentFamily+id, 5*time.Second)
	require.NoError(t, c.StoreSlidingRefresh(ctx, second, data, time.Hour, time.Now().Add(5*time.Second)))
	require.LessOrEqual(t, rdb.PTTL(ctx, currentFamily+id).Val(), 5*time.Second)
	require.NoError(t, c.EndSession(ctx, id))
	require.NoError(t, c.DeleteTokenFamily(ctx, id))
	ok, e = c.CheckSession(ctx, id, 17, true, time.Hour)
	require.NoError(t, e)
	require.False(t, ok)
	require.Error(t, c.StoreSlidingRefresh(ctx, hash, data, time.Hour, time.Now().Add(time.Hour)))
	d := *data
	d.FamilyID = uuid.NewString()
	require.NoError(t, c.StoreSlidingRefresh(ctx, second, &d, time.Hour, time.Time{}))
	require.NoError(t, c.EndUserSessions(ctx, d.UserID))
	ok, e = c.CheckSession(ctx, d.FamilyID, d.UserID, false, time.Hour)
	require.NoError(t, e)
	require.False(t, ok)
	require.Error(t, c.StoreSlidingRefresh(ctx, hash, &d, time.Hour, time.Now().Add(time.Hour)))
	d.FamilyID = uuid.NewString()
	h := uuid.NewString()
	require.NoError(t, c.StoreSlidingRefresh(ctx, h, &d, time.Millisecond*30, time.Time{}))
	require.Eventually(t, func() bool { ok, e := c.CheckSession(ctx, d.FamilyID, 17, false, time.Hour); return e == nil && !ok }, time.Second, time.Millisecond*20)
}
