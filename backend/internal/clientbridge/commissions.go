package clientbridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

// There are exactly 100,000 units of commission per fen paid. Never include
// a coupon, trial, face value, redemption, or wallet transfer in the basis.
const commissionUnitsPerFen = UnitsPerYuan / 100 / 10
const minCommissionTransfer = 10 * UnitsPerYuan

func accrueCommission(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ob_commissions(user_id,order_id,units)
 SELECT a.inviter_id,o.id,o.amount_fen*$2::bigint FROM ob_topup_orders o
 JOIN user_affiliates a ON a.user_id=o.user_id
 JOIN users u ON u.id=a.inviter_id AND u.status='active' AND u.deleted_at IS NULL
 WHERE o.id=$1 AND a.inviter_id<>o.user_id`, id, commissionUnitsPerFen)
	return err
}

// A late refund after transfer reduces the next available commission, never
// the inviter's paid balance. Failed refunds and pre-launch orders earn no entry.
func reverseCommission(ctx context.Context, tx *sql.Tx, refund string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ob_commissions(user_id,order_id,refund_id,units)
 SELECT a.user_id,a.order_id,r.id,-(r.amount_fen*$2::bigint)
 FROM ob_refunds r JOIN ob_commissions a ON a.order_id=r.order_id AND a.refund_id IS NULL
 WHERE r.id=$1 AND r.state='succeeded'`, refund, commissionUnitsPerFen)
	return err
}

func (s *Store) ReferralBalance(ctx context.Context, user int64) (json.RawMessage, error) {
	var raw []byte
	err := s.db.QueryRowContext(ctx, `WITH earnings AS (
 SELECT coalesce(sum(units),0) net, coalesce(sum(units) FILTER(WHERE order_id IS NOT NULL),0) total
 FROM ob_commissions WHERE user_id=$1
 ), legacy AS (
 SELECT coalesce(trunc(a.aff_quota*i.exchange_rate*100000000),0) old_units,
 coalesce(a.aff_quota,0)>0 AND i.user_id IS NULL review
 FROM (SELECT $1::bigint id) src LEFT JOIN user_affiliates a ON a.user_id=src.id LEFT JOIN ob_wallet_imports i ON i.user_id=src.id
 ), history AS (
 SELECT a.user_id, left(split_part(u.email,'@',1),1)||'***' masked, a.created_at,
 coalesce((SELECT sum(c.units) FROM ob_topup_orders o JOIN ob_commissions c ON c.order_id=o.id
 WHERE c.user_id=$1 AND o.user_id=a.user_id),0)::text earned_units
 FROM user_affiliates a JOIN users u ON u.id=a.user_id
 WHERE a.inviter_id=$1 ORDER BY a.created_at DESC,a.user_id DESC LIMIT 100)
 SELECT jsonb_build_object('available_units',(greatest(net,0)+old_units)::text,
 'pending_offset_units',greatest(-net,0)::text,'total_units',total::text,
 'legacy_units',old_units::text,'currency_review_required',review,
 'items',coalesce((SELECT jsonb_agg(jsonb_build_object('invitee',masked,'joined_at',created_at,'earned_units',earned_units)
 ORDER BY created_at DESC,user_id DESC) FROM history),'[]'))
 FROM earnings,legacy`, user).Scan(&raw)
	return raw, err
}

// Transfer under the user lock. Transfer rows in the two ledgers have the
// same idempotency key, including retries across upgrades. A reversal racing
// the snapshot remains a signed entry; we never zero or overwrite a balance.
func (s *Store) TransferReferral(ctx context.Context, user int64, op string) (string, error) {
	if err := checkIdempotency(op); err != nil {
		return "", err
	}
	var units int64
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		if err := lockUser(ctx, tx, user); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT coalesce((SELECT credited_units FROM ob_referral_transfers WHERE user_id=$1 AND operation_id=$2),0)
 + coalesce((SELECT -units FROM ob_commissions WHERE user_id=$1 AND transfer_operation=$2),0)`, user, op).Scan(&units); err != nil || units > 0 {
			return err
		}
		var current, legacy int64
		var amount, rate, currency string
		err := tx.QueryRowContext(ctx, `SELECT a.aff_quota::text,coalesce(i.source_currency,''),coalesce(i.exchange_rate,0)::text,
 coalesce(trunc(a.aff_quota*i.exchange_rate*100000000),0)::bigint FROM user_affiliates a
 LEFT JOIN ob_wallet_imports i ON i.user_id=a.user_id WHERE a.user_id=$1 AND a.aff_quota>0 FOR UPDATE OF a`, user).Scan(&amount, &currency, &rate, &legacy)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err = tx.QueryRowContext(ctx, "SELECT greatest(coalesce(sum(units),0),0)::bigint FROM ob_commissions WHERE user_id=$1", user).Scan(&current); err != nil {
			return err
		}
		units = legacy + current
		if units < minCommissionTransfer {
			if amount != "" && currency == "" {
				return fault(409, "referral_currency_requires_review")
			}
			if units == 0 {
				return fault(409, "no_available_commission")
			}
			return fault(409, "commission_below_minimum")
		}
		// Commission lands in a wallet, and a wallet ends legacy billing for
		// the account. One still holding legacy balance, keys or a
		// subscription has to come through the reviewed import first.
		if err = enroll(ctx, tx, user); err != nil {
			return err
		}
		if legacy > 0 {
			if err = transferLegacy(ctx, tx, user, op, amount, currency, rate, legacy); err != nil {
				return err
			}
		}
		if current == 0 {
			return nil
		}
		entry, err := credit(ctx, tx, user, "adjustment", "commission/"+op, 0, current)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO ob_commissions(user_id,transfer_operation,wallet_entry_id,units) VALUES($1,$2,$3,$4)`, user, op, entry, -current)
		return err
	})
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(units, 10), nil
}

// Old quota is only transferable using the approved original import snapshot.
func transferLegacy(ctx context.Context, tx *sql.Tx, user int64, op, amount, currency, rate string, units int64) error {
	var err error

	var sourceEntry int64
	err = tx.QueryRowContext(ctx, `WITH cleared AS (UPDATE user_affiliates SET aff_quota=0,updated_at=now() WHERE user_id=$1 RETURNING *)
     INSERT INTO user_affiliate_ledger(user_id,action,amount,aff_quota_after,aff_frozen_quota_after,aff_history_quota_after,created_at,updated_at)
     SELECT user_id,'transfer',$2::numeric,0,aff_frozen_quota,aff_history_quota,now(),now() FROM cleared RETURNING id`, user, amount).Scan(&sourceEntry)
	if err != nil {
		return err
	}
	entry, err := credit(ctx, tx, user, "adjustment", "referral/"+op, 0, units)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ob_referral_transfers(user_id,operation_id,affiliate_entry_id,wallet_entry_id,source_amount,source_currency,exchange_rate,credited_units) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, user, op, sourceEntry, entry, amount, currency, rate, units)
	return err
}
