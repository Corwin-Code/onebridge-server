package authflow

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func fixture(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	r := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return New(client, []byte("fixture secret only")), r
}
func TestEmailResendExpiryAndAtomicConsumption(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	id, code, e := s.IssueEmail(ctx, "a@example.test", "a@example.test", "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = s.IssueEmail(ctx, "a@example.test", "a@example.test", "127.0.0.2"); e == nil {
		t.Fatal("missing cooldown")
	}
	r.FastForward(time.Minute)
	next, correct, e := s.IssueEmail(ctx, "a@example.test", "a@example.test", "127.0.0.2")
	if e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.VerifyEmail(ctx, "a@example.test", id, code), ErrInvalid) {
		t.Fatal("stale challenge accepted")
	}
	var accepted atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.VerifyEmail(ctx, "a@example.test", next, correct) == nil {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	if accepted.Load() != 1 {
		t.Fatalf("consumed %d times", accepted.Load())
	}
	id, code, e = s.IssueEmail(ctx, "b@example.test", "b@example.test", "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	r.FastForward(TransactionTTL)
	if !errors.Is(s.VerifyEmail(ctx, "b@example.test", id, code), ErrInvalid) {
		t.Fatal("expired challenge accepted")
	}
}
func TestEmailAttemptAndHourlyLimits(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	id, code, e := s.IssueEmail(ctx, "a@example.test", "a@example.test", "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	for range 5 {
		if !errors.Is(s.VerifyEmail(ctx, "a@example.test", id, "wrong"), ErrInvalid) {
			t.Fatal("bad proof accepted")
		}
	}
	if !errors.Is(s.VerifyEmail(ctx, "a@example.test", id, code), ErrInvalid) {
		t.Fatal("too many attempts")
	}
	for i := 1; i < 5; i++ {
		r.FastForward(time.Minute)
		if _, _, e = s.IssueEmail(ctx, "a@example.test", "a@example.test", fmt.Sprint(i)); e != nil {
			t.Fatal(e)
		}
	}
	r.FastForward(time.Minute)
	var limited *Limited
	if _, _, e = s.IssueEmail(ctx, "a@example.test", "a@example.test", "different"); !errors.As(e, &limited) || limited.After <= 60 {
		t.Fatal("missing hourly mailbox cap")
	}
	for i := 0; i < 30; i++ {
		if _, _, e = s.IssueEmail(ctx, fmt.Sprintf("%d@example.test", i), fmt.Sprintf("%d@example.test", i), "same"); e != nil {
			t.Fatal(e)
		}
	}
	if _, _, e = s.IssueEmail(ctx, "extra@example.test", "extra@example.test", "same"); !errors.As(e, &limited) {
		t.Fatal("missing hourly IP cap")
	}
}
func TestHandoffCompareAndConsume(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	id, e := Nonce()
	if e != nil {
		t.Fatal(e)
	}
	value := []byte("verified fixture")
	if err := s.Put(ctx, "handoff", id, value, HandoffTTL); err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(ctx, "handoff", id, []byte("different")); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := s.Read(ctx, "browser", id); !errors.Is(err, ErrInvalid) {
		t.Fatal("wrong namespace")
	}
	if err := s.Consume(ctx, "handoff", id, value); err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(ctx, "handoff", id, value); !errors.Is(err, ErrInvalid) {
		t.Fatal("replay accepted")
	}
	if err := s.Put(ctx, "launch", id, value, TransactionTTL); err != nil {
		t.Fatal(err)
	}
	r.FastForward(TransactionTTL)
	if _, err := s.Read(ctx, "launch", id); !errors.Is(err, ErrInvalid) {
		t.Fatal("expired ticket accepted")
	}
}

func TestEmailCodeProvesOnlyItsPurpose(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	const mailbox = "a@example.test"
	id, code, e := s.IssueEmailFor(ctx, PasswordChange, mailbox, mailbox, "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.VerifyEmail(ctx, mailbox, id, code), ErrInvalid) {
		t.Fatal("a password code signed in")
	}
	// Each purpose waits a minute for its own next mail, not for the other's.
	var limited *Limited
	if _, _, e = s.IssueEmailFor(ctx, PasswordChange, mailbox, mailbox, "127.0.0.1"); !errors.As(e, &limited) {
		t.Fatal("missing cooldown")
	}
	login, loginCode, e := s.IssueEmail(ctx, mailbox, mailbox, "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.VerifyEmailFor(ctx, PasswordChange, mailbox, login, loginCode), ErrInvalid) {
		t.Fatal("a sign-in code confirmed a password")
	}
	// Each was asked for once with the wrong purpose, and is still good for its own.
	if e = s.VerifyEmailFor(ctx, PasswordChange, mailbox, id, code); e != nil {
		t.Fatal(e)
	}
	if e = s.VerifyEmail(ctx, mailbox, login, loginCode); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(s.VerifyEmailFor(ctx, PasswordChange, mailbox, id, code), ErrInvalid) {
		t.Fatal("a password code was taken twice")
	}
	r.FastForward(time.Minute)
	id, _, e = s.IssueEmailFor(ctx, PasswordChange, mailbox, mailbox, "127.0.0.1")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.CancelEmailFor(ctx, PasswordChange, mailbox, id); e != nil {
		t.Fatal(e)
	}
	if r.Exists(s.emailKey(PasswordChange, mailbox)) {
		t.Fatal("a cancelled code was kept")
	}
	// The two purposes draw on one hourly allowance of the mailbox: three
	// mails went out above, two more are left, whatever they are for.
	for _, purpose := range []string{"", PasswordChange} {
		r.FastForward(time.Minute)
		if _, _, e = s.IssueEmailFor(ctx, purpose, mailbox, mailbox, "127.0.0.1"); e != nil {
			t.Fatal(e)
		}
	}
	r.FastForward(time.Minute)
	for _, purpose := range []string{"", PasswordChange} {
		if _, _, e = s.IssueEmailFor(ctx, purpose, mailbox, mailbox, "127.0.0.1"); !errors.As(e, &limited) || limited.After <= CooldownSeconds {
			t.Fatalf("a sixth mail within the hour for %q: %v", purpose, e)
		}
	}
}

func TestWrongPasswordsPauseTheMailbox(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	const mailbox = "a@example.test"
	paused := func(who string) int64 {
		t.Helper()
		left, e := s.PasswordPaused(ctx, who)
		if e != nil {
			t.Fatal(e)
		}
		return left
	}
	miss := func(times int) {
		t.Helper()
		for range times {
			if e := s.MissPassword(ctx, mailbox); e != nil {
				t.Fatal(e)
			}
		}
	}
	miss(PasswordMisses - 1)
	if paused(mailbox) != 0 {
		t.Fatal("paused one miss early")
	}
	// The right password in between starts the count again.
	if e := s.ForgetPasswordMisses(ctx, mailbox); e != nil {
		t.Fatal(e)
	}
	miss(PasswordMisses - 1)
	if paused(mailbox) != 0 {
		t.Fatal("misses before a match were counted")
	}
	miss(1)
	if left := paused(mailbox); left != int64(PasswordPause.Seconds()) {
		t.Fatalf("paused for %d seconds", left)
	}
	if paused("b@example.test") != 0 {
		t.Fatal("another mailbox was paused")
	}
	r.FastForward(PasswordPause - time.Second)
	if paused(mailbox) != 1 {
		t.Fatal("the pause ended early")
	}
	r.FastForward(time.Second)
	if paused(mailbox) != 0 {
		t.Fatal("the pause did not end")
	}
	// Misses that are far apart never add up.
	miss(PasswordMisses - 1)
	r.FastForward(PasswordPause)
	miss(1)
	if paused(mailbox) != 0 {
		t.Fatal("misses outside the window were counted")
	}
}
