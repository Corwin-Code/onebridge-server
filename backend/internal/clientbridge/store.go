// Package clientbridge implements the OneBridge prepaid account and device boundary.
package clientbridge

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
)

const UnitsPerYuan int64 = 100_000_000

type Fault struct {
	Status    int
	Reason    string
	BindingID string
	// Detail says what was refused, for the person reading the error. The
	// gateway sends it as the message in place of the reason.
	Detail string
}

func (e *Fault) Error() string              { return e.Reason }
func fault(status int, reason string) error { return &Fault{Status: status, Reason: reason} }

type Store struct {
	feed        catalogFeed
	prices      atomic.Pointer[priceCache]
	priceNotify func(context.Context, int64)
	db          *sql.DB
	seal        cipher.AEAD
	origin      string
}

// The independently provisioned key protects only the short-lived binding replay material.
func New(db *sql.DB, origin string, key []byte) (*Store, error) {
	u, err := url.Parse(origin)
	if db == nil || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") || len(key) != 32 {
		return nil, errors.New("invalid OneBridge origin, database or replay key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	seal, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, origin: strings.TrimSuffix(origin, "/"), seal: seal}, nil
}

func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func token() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return "ob_device_" + hex.EncodeToString(secret), nil
}
func digest(value string) []byte { h := sha256.Sum256([]byte(value)); return h[:] }
func checkIdempotency(k string) error {
	if len(k) < 16 || len(k) > 128 || strings.TrimSpace(k) != k || strings.ContainsAny(k, "\r\n\x00") {
		return fault(400, "invalid_idempotency_key")
	}
	return nil
}
func queryError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fault(404, "not_found")
	}
	return err
}
func lockUser(ctx context.Context, tx *sql.Tx, user int64) error {
	var id int64
	return queryError(tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL AND status='active' FOR UPDATE", user).Scan(&id))
}

// Enroll an explicitly activated account while holding the same user lock as
// import. Existing spendable legacy instruments require the reviewed import path.
func enroll(ctx context.Context, tx *sql.Tx, user int64) error {
	if e := lockUser(ctx, tx, user); e != nil {
		return e
	}
	var eligible bool
	e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ob_wallets WHERE user_id=$1)
 OR (EXISTS(SELECT 1 FROM users WHERE id=$1 AND balance=0 AND frozen_balance=0)
 AND NOT EXISTS(SELECT 1 FROM api_keys WHERE user_id=$1 AND deleted_at IS NULL AND status='active')
 AND NOT EXISTS(SELECT 1 FROM user_subscriptions WHERE user_id=$1 AND deleted_at IS NULL AND status='active')
 AND NOT EXISTS(SELECT 1 FROM payment_orders WHERE user_id=$1 AND status NOT IN ('COMPLETED','REFUNDED','CANCELLED','EXPIRED','FAILED')))`, user).Scan(&eligible)
	if e != nil {
		return e
	}
	if !eligible {
		return fault(409, "legacy_balance_requires_review")
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO ob_wallets(user_id) VALUES($1) ON CONFLICT DO NOTHING", user)
	return e
}
func (s *Store) IsManaged(ctx context.Context, user int64) (bool, error) {
	var ok bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ob_wallets WHERE user_id=$1)", user).Scan(&ok)
	return ok, err
}

type balance struct{ paid, grant, heldPaid, heldGrant int64 }

func lockWallet(ctx context.Context, tx *sql.Tx, user int64) (balance, error) {
	var b balance
	err := tx.QueryRowContext(ctx, "SELECT available_paid,available_grant,held_paid,held_grant FROM ob_wallets WHERE user_id=$1 FOR UPDATE", user).Scan(&b.paid, &b.grant, &b.heldPaid, &b.heldGrant)
	if errors.Is(err, sql.ErrNoRows) {
		return b, fault(402, "insufficient_budget")
	}
	return b, err
}

type delta struct{ paid, grant, heldPaid, heldGrant int64 }

func record(ctx context.Context, tx *sql.Tx, user int64, operation, kind string, reservation any, d delta) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `INSERT INTO ob_wallet_entries(user_id,operation_id,kind,reservation_id,available_paid_delta,available_grant_delta,held_paid_delta,held_grant_delta)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`, user, operation, kind, reservation, d.paid, d.grant, d.heldPaid, d.heldGrant).Scan(&id)
	return id, err
}

// credit runs under the caller's transaction so payment/trial state and funds commit together.
func credit(ctx context.Context, tx *sql.Tx, user int64, kind, operation string, paid, grant int64) (int64, error) {
	if operation == "" || paid < 0 || grant < 0 {
		return 0, fmt.Errorf("invalid credit")
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO ob_wallets(user_id) VALUES ($1) ON CONFLICT DO NOTHING", user)
	if err != nil {
		return 0, err
	}
	if _, err = lockWallet(ctx, tx, user); err != nil {
		return 0, err
	}
	var id, p, g int64
	var oldKind string
	err = tx.QueryRowContext(ctx, "SELECT id,kind,available_paid_delta,available_grant_delta FROM ob_wallet_entries WHERE user_id=$1 AND operation_id=$2", user, operation).Scan(&id, &oldKind, &p, &g)
	if err == nil {
		if oldKind != kind || p != paid || g != grant {
			return 0, fault(409, "operation_conflict")
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return record(ctx, tx, user, operation, kind, nil, delta{paid: paid, grant: grant})
}
