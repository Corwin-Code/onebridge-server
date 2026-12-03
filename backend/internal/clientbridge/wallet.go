package clientbridge

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
)

// These values are produced by the server's tariff calculator at admission.
type Admission struct {
	UserID                              int64
	BindingID, RequestID, TariffVersion string
	BodyHash                            []byte
	OutputCap, Hold                     int64
	EvidenceDeadline                    time.Time
}

func (s *Store) Reserve(ctx context.Context, a Admission) (id string, err error) {
	if a.UserID <= 0 || a.RequestID == "" || a.TariffVersion == "" || len(a.BodyHash) != 32 || a.Hold <= 0 || a.OutputCap < 1 || !a.EvidenceDeadline.After(time.Now()) {
		return "", fault(422, "unsupported_budget_profile")
	}
	err = s.transaction(ctx, func(tx *sql.Tx) error {
		b, e := lockWallet(ctx, tx, a.UserID)
		if e != nil {
			return e
		}
		var hash []byte
		var version, binding string
		var cap, held int64
		e = tx.QueryRowContext(ctx, `SELECT id,fingerprint,tariff_version,output_cap,held_paid+held_grant,COALESCE(binding_id::text,'')
            FROM ob_reservations WHERE user_id=$1 AND request_id=$2`, a.UserID, a.RequestID).Scan(&id, &hash, &version, &cap, &held, &binding)
		if e == nil {
			if !bytes.Equal(hash, a.BodyHash) || cap != a.OutputCap || held != a.Hold || version != a.TariffVersion || binding != a.BindingID {
				return fault(409, "reservation_conflict")
			}
			return nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var allowed bool
		e = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM ob_routes r JOIN ob_tariff_versions t ON t.version=r.tariff_version
            JOIN ob_device_bindings b ON b.tool=t.tool WHERE r.enabled AND t.effective_at<=now() AND t.version=$1 AND b.user_id=$2 AND b.id=$3 AND b.state='active' AND b.expires_at>now())`, a.TariffVersion, a.UserID, a.BindingID).Scan(&allowed)
		if e != nil {
			return e
		}
		if !allowed {
			return fault(503, "route_budget_unverified")
		}
		if b.grant+b.heldGrant > 0 || b.paid+b.grant <= 5*UnitsPerYuan {
			var busy bool
			e = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM ob_reservations WHERE user_id=$1 AND state IN ('reserved','dispatching','pending_evidence'))", a.UserID).Scan(&busy)
			if e != nil {
				return e
			}
			if busy {
				return fault(429, "concurrency_limited")
			}
		}
		if a.Hold > b.grant+b.paid {
			return fault(402, "insufficient_budget")
		}
		g := min(b.grant, a.Hold)
		p := a.Hold - g
		id = uuid.NewString()
		_, e = tx.ExecContext(ctx, `INSERT INTO ob_reservations(id,user_id,binding_id,request_id,fingerprint,tariff_version,output_cap,held_paid,held_grant,state,deadline)
            VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'reserved',$10)`, id, a.UserID, a.BindingID, a.RequestID, a.BodyHash, a.TariffVersion, a.OutputCap, p, g, a.EvidenceDeadline)
		if e != nil {
			return e
		}
		_, e = record(ctx, tx, a.UserID, "reserve/"+id, "reserve", id, delta{-p, -g, p, g})
		return e
	})
	return
}

// Dispatch consumes the single physical send permission, rechecking the binding
// under a row lock shared with revocation. Network I/O starts after commit.
func (s *Store) Dispatch(ctx context.Context, id string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var binding string
		err := tx.QueryRowContext(ctx, `SELECT b.id FROM ob_device_bindings b JOIN ob_reservations r ON (r.user_id,r.binding_id)=(b.user_id,b.id)
            WHERE r.id=$1 AND b.state='active' AND b.expires_at>now() FOR SHARE OF b`, id).Scan(&binding)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(403, "device_revoked")
		}
		if err != nil {
			return err
		}
		var sent string
		err = tx.QueryRowContext(ctx, `UPDATE ob_reservations r SET state='dispatching',attempt_id=$2
            WHERE r.id=$1 AND r.state='reserved' AND r.deadline>now()
            AND EXISTS (SELECT 1 FROM ob_routes a WHERE a.tariff_version=r.tariff_version AND a.enabled) RETURNING attempt_id`, id, uuid.NewString()).Scan(&sent)
		if errors.Is(err, sql.ErrNoRows) {
			return fault(409, "dispatch_unavailable")
		}
		return err
	})
}

type Metering struct {
	Input, Output, CacheRead, CacheCreation, TTFT, Savings *int64
}
type Receipt struct {
	Reference   string
	RetailUnits int64
	Metering    Metering
}

func (s *Store) MarkUncertain(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE ob_reservations SET state='pending_evidence' WHERE id=$1 AND state='dispatching'", id)
	return err
}

// Settle captures once. A nil receipt releases an unsent hold or an expired
// unresolved send. A late receipt cannot debit a previously released wallet.
func (s *Store) Settle(ctx context.Context, id string, receipt *Receipt) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		var user, p, g int64
		var version, state string
		var oldRef sql.NullString
		var oldCost sql.NullInt64
		var expired bool
		err := tx.QueryRowContext(ctx, "SELECT user_id FROM ob_reservations WHERE id=$1", id).Scan(&user)
		if err != nil {
			return queryError(err)
		}
		if _, err = lockWallet(ctx, tx, user); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `SELECT held_paid,held_grant,tariff_version,state,receipt_ref,captured_units,deadline<=now()
            FROM ob_reservations WHERE id=$1 FOR UPDATE`, id).Scan(&p, &g, &version, &state, &oldRef, &oldCost, &expired)
		if err != nil {
			return err
		}
		if receipt != nil && (receipt.Reference == "" || receipt.RetailUnits < 0) {
			return fault(422, "invalid_receipt")
		}
		if state == "settled" || state == "released" {
			if state == "released" && receipt == nil {
				return nil
			}
			if receipt != nil && state == "settled" && oldRef.String == receipt.Reference && oldCost.Int64 == min(receipt.RetailUnits, p+g) {
				return nil
			}
			return fault(409, "settlement_conflict")
		}
		var amount int64
		var ref any
		var m Metering
		kind, next := "release", "released"
		if receipt == nil {
			if state != "reserved" && !expired {
				return fault(409, "awaiting_evidence")
			}
		} else {
			if state == "reserved" {
				return fault(409, "request_not_sent")
			}
			kind, next = "settle", "settled"
			amount = min(receipt.RetailUnits, p+g)
			ref = receipt.Reference
			m = receipt.Metering
			if amount < receipt.RetailUnits {
				_, err = tx.ExecContext(ctx, "UPDATE ob_routes SET enabled=false WHERE tariff_version=$1", version)
				if err != nil {
					return err
				}
			}
		}
		fromGrant := min(amount, g)
		_, err = record(ctx, tx, user, "terminal/"+id, kind, id, delta{p - (amount - fromGrant), g - fromGrant, -p, -g})
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE ob_reservations SET state=$2,captured_units=$3,receipt_ref=$4,settled_at=now(),
          input_tokens=$5,output_tokens=$6,cache_read_tokens=$7,cache_creation_tokens=$8,ttft_ms=$9,cache_difference_units=$10 WHERE id=$1`,
			id, next, amount, ref, m.Input, m.Output, m.CacheRead, m.CacheCreation, m.TTFT, m.Savings)
		return err
	})
}

func (s *Store) ReleaseExpired(ctx context.Context, limit int) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM ob_reservations WHERE state IN ('reserved','dispatching','pending_evidence')
        AND deadline<=now() ORDER BY deadline LIMIT $1`, limit)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		if err = s.Settle(ctx, id, nil); err != nil {
			var f *Fault
			if !errors.As(err, &f) || f.Reason != "settlement_conflict" {
				return err
			}
		}
	}
	_, err = s.db.ExecContext(ctx, "UPDATE ob_bind_operations SET sealed_key=NULL WHERE sealed_key IS NOT NULL AND replay_until<=now()")
	return err
}
