//go:build integration

package authflow

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/redis/go-redis/v9"
)

func TestRedisAcrossInstances(t *testing.T) {
	raw := os.Getenv("ONEBRIDGE_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("set ONEBRIDGE_TEST_REDIS_URL to an isolated test Redis")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	one, two := redis.NewClient(opts), redis.NewClient(opts)
	t.Cleanup(func() { _ = one.Close(); _ = two.Close() })
	secret, err := Nonce()
	if err != nil {
		t.Fatal(err)
	}
	stores := []*Store{New(one, []byte(secret)), New(two, []byte(secret))}
	ctx := context.Background()
	id, code, err := stores[0].IssueEmail(ctx, "fixture@example.test", "fixture@example.test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	var limited *Limited
	if _, _, err = stores[1].IssueEmail(ctx, "fixture+alias@example.test", "fixture@example.test", "127.0.0.2"); !errors.As(err, &limited) {
		t.Fatal("alias exceeded the shared cooldown")
	}
	if err = stores[1].VerifyEmail(ctx, "fixture+alias@example.test", id, code); !errors.Is(err, ErrInvalid) {
		t.Fatal("mail identity changed")
	}
	handoff, err := Nonce()
	if err != nil {
		t.Fatal(err)
	}
	record := []byte("synthetic verified identity")
	if err = stores[0].Put(ctx, "handoff", handoff, record, HandoffTTL); err != nil {
		t.Fatal(err)
	}
	got, err := stores[1].Read(ctx, "handoff", handoff)
	if err != nil || !bytes.Equal(got, record) {
		t.Fatal("handoff was not shared")
	}
	var mailWins, oauthWins atomic.Int32
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Add(1)
		go func(s *Store) {
			defer wg.Done()
			if e := s.VerifyEmail(ctx, "fixture@example.test", id, code); e == nil {
				mailWins.Add(1)
			} else if !errors.Is(e, ErrInvalid) {
				t.Error(e)
			}
			if e := s.Consume(ctx, "handoff", handoff, record); e == nil {
				oauthWins.Add(1)
			} else if !errors.Is(e, ErrInvalid) {
				t.Error(e)
			}
		}(stores[i%2])
	}
	wg.Wait()
	if mailWins.Load() != 1 || oauthWins.Load() != 1 {
		t.Fatalf("expected one of each, got email=%d OAuth=%d", mailWins.Load(), oauthWins.Load())
	}
}
