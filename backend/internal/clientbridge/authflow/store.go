// Package authflow stores short-lived desktop login proofs across gateway instances.
package authflow

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	TransactionTTL = 5 * time.Minute
	// ApprovalTTL is how long a sign-in opened in a browser waits to be
	// approved there. The person may have to sign in to the site first, with a
	// code that comes by mail.
	ApprovalTTL     = 10 * time.Minute
	HandoffTTL      = time.Minute
	CooldownSeconds = 60
	prefix          = "onebridge:auth:v1:"

	// PasswordChange is the purpose of a code that confirms a new password
	// for the account that is already signed in.
	PasswordChange = "password"
	// A mailbox whose password was given wrong PasswordMisses times within
	// PasswordPause takes no password for that long. A code sent to the
	// mailbox still signs its owner in.
	PasswordMisses = 10
	PasswordPause  = 15 * time.Minute
)

var ErrInvalid = errors.New("invalid or expired desktop login")

type Limited struct{ After int64 }

func (e *Limited) Error() string { return "desktop login rate limited" }

type Store struct {
	redis  *redis.Client
	secret []byte
}

func New(client *redis.Client, key []byte) *Store {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("onebridge/desktop-login/v1"))
	return &Store{redis: client, secret: mac.Sum(nil)}
}
func Nonce() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}
func (s *Store) hash(parts ...string) string {
	mac := hmac.New(sha256.New, s.secret)
	for _, p := range parts {
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(p))
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

var issueEmail = redis.NewScript(`
local cooldown = redis.call('TTL', KEYS[2])
if cooldown > 0 then return cooldown end
for i = 3,4 do
  local ceiling = i == 3 and 5 or 30
  if tonumber(redis.call('GET',KEYS[i]) or '0') >= ceiling then
    return math.max(1,redis.call('TTL',KEYS[i]))
  end
end
for i = 3,4 do
  if redis.call('INCR',KEYS[i]) == 1 then redis.call('EXPIRE',KEYS[i],3600) end
end
redis.call('SET',KEYS[2],1,'EX',ARGV[4])
redis.call('HSET',KEYS[1],'id',ARGV[1],'proof',ARGV[2],'remaining',5)
redis.call('EXPIRE',KEYS[1],ARGV[3])
return 0
`)

// A code is kept, and checked, under the purpose it was mailed for, so the
// code of one purpose proves nothing for another. The purpose of a sign-in is
// the empty one.
func (s *Store) emailKey(purpose, email string) string {
	if purpose == "" {
		return prefix + "email:" + s.hash("email", email)
	}
	return prefix + "email:" + s.hash("email", purpose, email)
}
func (s *Store) emailProof(purpose, email, id, code string) string {
	if purpose == "" {
		return s.hash("otp", email, id, code)
	}
	return s.hash("otp", purpose, email, id, code)
}
func (s *Store) IssueEmail(ctx context.Context, email, mailboxQuota, ip string) (id, code string, err error) {
	return s.IssueEmailFor(ctx, "", email, mailboxQuota, ip)
}

// IssueEmailFor counts against the same hourly allowance of the mailbox and
// of the address as a sign-in code does. The minute between two mails is kept
// per purpose: whoever just signed in by a code can ask straight away for the
// code that confirms a password.
func (s *Store) IssueEmailFor(ctx context.Context, purpose, email, mailboxQuota, ip string) (id, code string, err error) {
	id, err = Nonce()
	if err != nil {
		return "", "", err
	}
	number, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", "", err
	}
	code = fmt.Sprintf("%06d", number.Int64())
	key := s.emailKey(purpose, email)
	quota := prefix + "delivery:" + s.hash("delivery", mailboxQuota)
	cooldown := quota + ":cooldown"
	if purpose != "" {
		cooldown += ":" + purpose
	}
	keys := []string{key, cooldown, quota + ":hour", prefix + "ip:" + s.hash("ip", ip)}
	delay, err := issueEmail.Run(ctx, s.redis, keys, id, s.emailProof(purpose, email, id, code), int(TransactionTTL.Seconds()), CooldownSeconds).Int64()
	if err != nil {
		return "", "", err
	}
	if delay > 0 {
		return "", "", &Limited{After: delay}
	}
	return id, code, nil
}

var verifyEmail = redis.NewScript(`
if redis.call('HGET',KEYS[1],'id') ~= ARGV[1] then return 0 end
if redis.call('HGET',KEYS[1],'proof') == ARGV[2] then
  redis.call('DEL',KEYS[1]); return 1
end
if redis.call('HINCRBY',KEYS[1],'remaining',-1) <= 0 then redis.call('DEL',KEYS[1]) end
return 0
`)

func (s *Store) VerifyEmail(ctx context.Context, email, id, code string) error {
	return s.VerifyEmailFor(ctx, "", email, id, code)
}
func (s *Store) VerifyEmailFor(ctx context.Context, purpose, email, id, code string) error {
	n, err := verifyEmail.Run(ctx, s.redis, []string{s.emailKey(purpose, email)}, id, s.emailProof(purpose, email, id, code)).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalid
	}
	return nil
}

var cancelEmail = redis.NewScript(`
if redis.call('HGET',KEYS[1],'id') == ARGV[1] then return redis.call('DEL',KEYS[1]) end
return 0
`)

func (s *Store) CancelEmail(ctx context.Context, email, id string) error {
	return s.CancelEmailFor(ctx, "", email, id)
}
func (s *Store) CancelEmailFor(ctx context.Context, purpose, email, id string) error {
	return cancelEmail.Run(ctx, s.redis, []string{s.emailKey(purpose, email)}, id).Err()
}

var missPassword = redis.NewScript(`
local n = redis.call('INCR',KEYS[1])
if n == 1 then redis.call('EXPIRE',KEYS[1],ARGV[1]) end
if n >= tonumber(ARGV[2]) then
  redis.call('SET',KEYS[2],1,'EX',ARGV[1])
  redis.call('DEL',KEYS[1])
end
return 0
`)

func (s *Store) passwordKeys(email string) []string {
	base := prefix + "password:" + s.hash("password", email)
	return []string{base + ":misses", base + ":pause"}
}

// PasswordPaused reports for how many seconds the mailbox takes no password.
func (s *Store) PasswordPaused(ctx context.Context, email string) (int64, error) {
	left, err := s.redis.TTL(ctx, s.passwordKeys(email)[1]).Result()
	if err != nil || left <= 0 {
		return 0, err
	}
	return int64((left + time.Second - 1) / time.Second), nil
}

// MissPassword counts a wrong password for the mailbox, whether or not an
// account has it, so that the answer tells nothing about which mailboxes do.
func (s *Store) MissPassword(ctx context.Context, email string) error {
	return missPassword.Run(ctx, s.redis, s.passwordKeys(email), int(PasswordPause.Seconds()), PasswordMisses).Err()
}

// ForgetPasswordMisses starts the count again once the password was given
// right, or once the owner of the mailbox chose a new one.
func (s *Store) ForgetPasswordMisses(ctx context.Context, email string) error {
	return s.redis.Del(ctx, s.passwordKeys(email)...).Err()
}

func (s *Store) key(stage, id string) string { return prefix + stage + ":" + s.hash("ticket", id) }
func (s *Store) Put(ctx context.Context, stage, id string, value []byte, ttl time.Duration) error {
	ok, err := s.redis.SetNX(ctx, s.key(stage, id), value, ttl).Result()
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("duplicate desktop login ticket")
	}
	return nil
}
func (s *Store) Read(ctx context.Context, stage, id string) ([]byte, error) {
	b, err := s.redis.Get(ctx, s.key(stage, id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrInvalid
	}
	return b, err
}

var consumeMatch = redis.NewScript(`
if redis.call('GET',KEYS[1]) == ARGV[1] then return redis.call('DEL',KEYS[1]) end
return 0
`)

// Consume compares the complete record that the caller validated before deletion.
func (s *Store) Consume(ctx context.Context, stage, id string, value []byte) error {
	n, err := consumeMatch.Run(ctx, s.redis, []string{s.key(stage, id)}, value).Int()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInvalid
	}
	return nil
}
