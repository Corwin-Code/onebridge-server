package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const currentFamily = "ob:session:current:"
const endedFamily = "ob:session:ended:"
const refreshOwner = "ob:session:owner:"

// Rotation inherits the family deadline. Only genuine activity extends it.
var putSession = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])~=0 then return 0 end
local ttl=tonumber(ARGV[2])
if ARGV[3]=='rotate' then
  local old=redis.call('PTTL',KEYS[2])
  if old>0 then ttl=old else ttl=math.min(ttl,tonumber(ARGV[4])) end
end
if ttl<=0 then return 0 end
redis.call('SET',KEYS[2],ARGV[5],'PX',ttl)
redis.call('SET',KEYS[3],ARGV[1],'PX',ttl)
redis.call('SET',KEYS[4],ARGV[6],'PX',ttl)
redis.call('SADD',KEYS[5],ARGV[5]);redis.call('PEXPIRE',KEYS[5],ttl)
redis.call('SADD',KEYS[6],ARGV[5])
if redis.call('PTTL',KEYS[6])<ttl then redis.call('PEXPIRE',KEYS[6],ttl) end
return 1`)

func (c *refreshTokenCache) StoreSlidingRefresh(ctx context.Context, hash string, d *service.RefreshTokenData, ttl time.Duration, previous time.Time) error {
	raw, e := json.Marshal(d)
	if e != nil {
		return e
	}
	mode := "new"
	if !previous.IsZero() {
		mode = "rotate"
	}
	id := d.FamilyID
	n, e := putSession.Run(ctx, c.rdb, []string{endedFamily + id, currentFamily + id, refreshTokenKey(hash), refreshOwner + hash, tokenFamilyKey(id), userRefreshTokensKey(d.UserID)}, raw, ttl.Milliseconds(), mode, time.Until(previous).Milliseconds(), hash, id).Int()
	if e == nil && n == 0 {
		return service.ErrTokenRevoked
	}
	return e
}

var checkSession = redis.NewScript(`
if redis.call('EXISTS',KEYS[1])~=0 then return 0 end
if ARGV[1]=='standalone' then return 1 end
local current=redis.call('GET',KEYS[2])
if not current then
  for _,hash in ipairs(redis.call('SMEMBERS',KEYS[3])) do
    local ttl=redis.call('PTTL',ARGV[4]..hash)
    if ttl>0 then current=hash;redis.call('SET',KEYS[2],hash,'PX',ttl);break end
  end
end
if not current then return 0 end
if ARGV[2]=='touch' then
  local ttl=tonumber(ARGV[3])
  redis.call('PEXPIRE',KEYS[2],ttl);redis.call('PEXPIRE',KEYS[3],ttl)
  redis.call('PEXPIRE',ARGV[4]..current,ttl)
  redis.call('SET',ARGV[5]..current,ARGV[6],'PX',ttl)
  if redis.call('PTTL',KEYS[4])<ttl then redis.call('PEXPIRE',KEYS[4],ttl) end
end
return 1`)

func (c *refreshTokenCache) CheckSession(ctx context.Context, id string, user int64, activity bool, ttl time.Duration) (bool, error) {
	kind, mode := "paired", "check"
	if len(id) == 16 {
		kind = "standalone"
	}
	if activity {
		mode = "touch"
	}
	n, e := checkSession.Run(ctx, c.rdb, []string{endedFamily + id, currentFamily + id, tokenFamilyKey(id), userRefreshTokensKey(user)}, kind, mode, ttl.Milliseconds(), refreshTokenKeyPrefix, refreshOwner, id).Int()
	return n == 1, e
}
func (c *refreshTokenCache) EndSession(ctx context.Context, id string) error {
	pipe := c.rdb.TxPipeline()
	pipe.Set(ctx, endedFamily+id, "1", 90*24*time.Hour)
	pipe.Del(ctx, currentFamily+id)
	_, e := pipe.Exec(ctx)
	return e
}

// Mark every family before releasing the user index, including a refresh being rotated.
var endUserSessions = redis.NewScript(`
for _,hash in ipairs(redis.call('SMEMBERS',KEYS[1])) do
  local family=redis.call('GET',ARGV[1]..hash)
  if not family then
    local blob=redis.call('GET',ARGV[2]..hash)
    if blob then family=cjson.decode(blob).family_id end
  end
  if family then
    redis.call('SET',ARGV[3]..family,'1','EX',ARGV[6])
    redis.call('DEL',ARGV[4]..family,ARGV[5]..family)
  end
  redis.call('DEL',ARGV[1]..hash,ARGV[2]..hash)
end
return redis.call('DEL',KEYS[1])`)

func (c *refreshTokenCache) EndUserSessions(ctx context.Context, userID int64) error {
	return endUserSessions.Run(ctx, c.rdb, []string{userRefreshTokensKey(userID)}, refreshOwner,
		refreshTokenKeyPrefix, endedFamily, currentFamily, tokenFamilyPrefix, int((90*24*time.Hour)/time.Second)).Err()
}

func (c *refreshTokenCache) RefreshFamily(ctx context.Context, hash string) (string, error) {
	id, e := c.rdb.Get(ctx, refreshOwner+hash).Result()
	if !errors.Is(e, redis.Nil) {
		return id, e
	}
	d, e := c.GetRefreshToken(ctx, hash)
	if errors.Is(e, service.ErrRefreshTokenNotFound) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	return d.FamilyID, nil
}
