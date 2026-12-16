package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
	"github.com/tidwall/gjson"
)

const catalogTopic = "onebridge:catalog:published"
const affinityTTL = 15 * time.Minute

type modelRouter struct {
	redis     *redis.Client
	cache     service.GatewayCache
	acquire   func(context.Context, int64, int) (*service.AcquireResult, error)
	threshold int
	cooldown  time.Duration
}

func newModelRouter(r *redis.Client, cache service.GatewayCache, acquire func(context.Context, int64, int) (*service.AcquireResult, error), threshold, seconds int) *modelRouter {
	if threshold < 1 {
		threshold = 3
	}
	if seconds < 1 {
		seconds = 60
	}
	return &modelRouter{r, cache, acquire, threshold, time.Duration(seconds) * time.Second}
}

func modelSession(user int64, n clientbridge.NativeRequest, header string) string {
	seed := gjson.GetBytes(n.Body, "prompt_cache_key").String()
	if seed == "" {
		seed = header
	}
	if seed == "" {
		seed = gjson.GetBytes(n.Body, "metadata.session_id").String()
	}
	sum := sha256.Sum256([]byte(strconv.FormatInt(user, 10) + "\x00" + n.Model + "\x00" + seed))
	return hex.EncodeToString(sum[:])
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

func (r *modelRouter) observe(ctx context.Context, group int64, failed bool) (bool, error) {
	key := circuitKey(group)
	result := "ok"
	if failed {
		result = "fail"
	}
	n, err := updateBreaker.Run(ctx, r.redis, []string{key + ":open", key + ":streak"}, result, r.threshold, r.cooldown.Milliseconds()).Int()
	return n == 1, err
}

func (r *modelRouter) binding(ctx context.Context, g int64, k string) (int64, error) {
	id, e := r.cache.GetSessionAccountID(ctx, g, k)
	if errors.Is(e, service.ErrStickySessionNotFound) {
		return 0, nil
	}
	return id, e
}

func (r *modelRouter) bind(ctx context.Context, g int64, k string, id, previous int64) error {
	// Use the scheduler's atomic compare-and-bind so a delayed request cannot
	// silently overwrite a new binding installed by another instance.
	cas, ok := r.cache.(service.GatewayStickySessionCompareCache)
	if !ok {
		return errors.New("atomic affinity unavailable")
	}
	ok, err := cas.CompareAndBindSessionAccountID(ctx, g, k, id, []int64{previous}, affinityTTL)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("session binding changed")
	}
	return nil
}

type modelTarget struct {
	clientbridge.Target
	release func()
}

var errNoTarget = errors.New("no eligible account")

// Never leave a functioning group because an individual account is busy.
// The group key is separate from the native account-in-group binding.
func (r *modelRouter) choose(ctx context.Context, session string, targets []clientbridge.Target, tried map[int64]bool) (modelTarget, error) {
	var empty modelTarget
	groupKey, accountKey := "ob:group:"+session, "ob:account:"+session
	pinned, e := r.binding(ctx, 0, groupKey)
	if e != nil {
		return empty, e
	}
	groups := make([]int64, 0)
	for _, t := range targets {
		if len(groups) == 0 || groups[len(groups)-1] != t.Group {
			groups = append(groups, t.Group)
		}
	}
	if i := slices.Index(groups, pinned); i >= 0 {
		groups = slices.Concat(groups[i:], groups[:i])
	}
	for _, g := range groups {
		open, err := r.redis.Exists(ctx, circuitKey(g)+":open").Result()
		if err != nil {
			return empty, err
		}
		if open != 0 {
			continue
		}
		last, err := r.binding(ctx, g, accountKey)
		if err != nil {
			return empty, err
		}
		for pass := 0; pass < 2; pass++ {
			for _, t := range targets {
				if t.Group != g || t.Account == 0 || tried[t.Account] || (t.Account == last) != (pass == 0) {
					continue
				}
				free, err := r.acquire(ctx, t.Account, t.Concurrency)
				if err != nil {
					return empty, err
				}
				if free == nil || !free.Acquired {
					continue
				}
				release := free.ReleaseFunc
				if release == nil {
					release = func() {}
				}
				if err = r.bind(ctx, g, accountKey, t.Account, last); err == nil {
					err = r.bind(ctx, 0, groupKey, g, pinned)
				}
				if err != nil {
					release()
					return empty, err
				}
				return modelTarget{t, release}, nil
			}
		}
		// A busy group, or one isolated 429, is not an open circuit.
		return empty, errNoTarget
	}
	return empty, errNoTarget
}
